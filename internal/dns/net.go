package dns

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// Net looks records up at the domain's own name servers first. The system's resolver may remember for half an hour that
// a record wasn't there, which is no good to someone who's just added it. It's still asked when that finds nothing, for
// networks that block other DNS servers, and for records that are aliases.
type Net struct {
	system net.Resolver
	mu     sync.Mutex
	zones  map[string]zone
	// port is 53, except in tests.
	port string
}

type zone struct {
	name    string
	servers []string
	found   time.Time
}

func (n *Net) LookupTXT(ctx context.Context, name string) ([]string, error) {
	if r := n.direct(ctx, name); r != nil {
		quick, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		if found, err := r.LookupTXT(quick, dot(name)); err == nil && len(found) > 0 {
			return found, nil
		}
	}
	return n.system.LookupTXT(ctx, name)
}

func (n *Net) LookupMXHosts(ctx context.Context, name string) ([]string, error) {
	var mxs []*net.MX
	var err error
	if r := n.direct(ctx, name); r != nil {
		quick, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		mxs, _ = r.LookupMX(quick, dot(name))
	}
	if len(mxs) == 0 {
		mxs, err = n.system.LookupMX(ctx, name)
	}
	hosts := make([]string, len(mxs))
	for i, m := range mxs {
		hosts[i] = m.Host
	}
	return hosts, err
}

func (n *Net) LookupHost(ctx context.Context, name string) ([]string, error) {
	if r := n.direct(ctx, name); r != nil {
		quick, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		if found, err := r.LookupHost(quick, dot(name)); err == nil && len(found) > 0 {
			return found, nil
		}
	}
	return n.system.LookupHost(ctx, name)
}

// LookupAddr is the names an IP address says it has: its reverse DNS.
func (n *Net) LookupAddr(ctx context.Context, ip string) ([]string, error) {
	if name := reverse(ip); name != "" {
		if r := n.direct(ctx, name); r != nil {
			quick, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			if found, err := r.LookupAddr(quick, ip); err == nil && len(found) > 0 {
				return found, nil
			}
		}
	}
	return n.system.LookupAddr(ctx, ip)
}

// LookupAlias is where a CNAME record points, or "" without one. The standard library only follows them to an address,
// and these don't always lead to one.
func (n *Net) LookupAlias(ctx context.Context, name string) (string, error) {
	r := n.direct(ctx, name)
	if r == nil {
		return "", errors.New("can't find the name servers of " + name)
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	q, err := dnsmessage.NewName(dot(name))
	if err != nil {
		return "", err
	}
	id := uint16(time.Now().UnixNano())
	ask := dnsmessage.Message{Header: dnsmessage.Header{ID: id}, Questions: []dnsmessage.Question{{Name: q, Type: dnsmessage.TypeCNAME, Class: dnsmessage.ClassINET}}}
	raw, err := ask.Pack()
	if err != nil {
		return "", err
	}
	c, err := r.Dial(ctx, "udp", "")
	if err != nil {
		return "", err
	}
	defer c.Close()
	end, _ := ctx.Deadline()
	c.SetDeadline(end)
	if _, err := c.Write(raw); err != nil {
		return "", err
	}
	buf := make([]byte, 1500)
	size, err := c.Read(buf)
	if err != nil {
		return "", err
	}
	var said dnsmessage.Message
	if err := said.Unpack(buf[:size]); err != nil || said.ID != id {
		return "", errors.New("a name server gave an answer that can't be read")
	}
	for _, a := range said.Answers {
		if to, ok := a.Body.(*dnsmessage.CNAMEResource); ok {
			return strings.TrimSuffix(to.CNAME.String(), "."), nil
		}
	}
	return "", nil
}

// reverse is where an IPv4 address's names are kept: 4.3.2.1.in-addr.arpa for 1.2.3.4.
func reverse(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil || !a.Is4() {
		return ""
	}
	b := a.As4()
	return fmt.Sprintf("%d.%d.%d.%d.in-addr.arpa", b[3], b[2], b[1], b[0])
}

// dot keeps the machine's search domains out of it.
func dot(name string) string { return strings.TrimSuffix(name, ".") + "." }

// direct is a resolver that asks the name servers in charge of a name, or nil when they can't be found.
func (n *Net) direct(ctx context.Context, name string) *net.Resolver {
	_, servers := n.Zone(ctx, name)
	if len(servers) == 0 {
		return nil
	}
	port := n.port
	if port == "" {
		port = "53"
	}
	next := 0
	var mu sync.Mutex
	return &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		mu.Lock()
		server := servers[next%len(servers)]
		next++
		mu.Unlock()
		return (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, network, net.JoinHostPort(strings.TrimSuffix(server, "."), port))
	}}
}

// Zone finds the domain whose name servers are in charge of a name: acme.com for agents.acme.com, usually.
func (n *Net) Zone(ctx context.Context, name string) (string, []string) {
	labels := strings.Split(strings.ToLower(strings.TrimSuffix(name, ".")), ".")
	for i := 0; i+1 < len(labels); i++ {
		candidate := strings.Join(labels[i:], ".")
		if strings.HasPrefix(candidate, "_") {
			continue
		}
		n.mu.Lock()
		z, ok := n.zones[candidate]
		n.mu.Unlock()
		if !ok || time.Since(z.found) > 5*time.Minute {
			quick, cancel := context.WithTimeout(ctx, 4*time.Second)
			ns, err := n.system.LookupNS(quick, candidate+".")
			cancel()
			z = zone{name: candidate, found: time.Now()}
			if len(ns) == 0 && !Answered(err) {
				// Nobody said there isn't one, so it's soon asked again.
				z.found = z.found.Add(10*time.Second - 5*time.Minute)
			}
			for _, s := range ns {
				z.servers = append(z.servers, s.Host)
			}
			n.mu.Lock()
			if n.zones == nil || len(n.zones) > 1000 {
				n.zones = map[string]zone{}
			}
			n.zones[candidate] = z
			n.mu.Unlock()
		}
		if len(z.servers) > 0 {
			return z.name, z.servers
		}
	}
	return "", nil
}

// Provider is who runs a domain's DNS, going by its name servers, and where to change it.
func Provider(servers []string) (name, url string) {
	for _, p := range []struct{ in, name, url string }{
		{".ns.cloudflare.com", "Cloudflare", "https://dash.cloudflare.com"},
		{".awsdns-", "Amazon Route 53", "https://console.aws.amazon.com/route53/v2/hostedzones"},
		{".domaincontrol.com", "GoDaddy", "https://dcc.godaddy.com"},
		{".registrar-servers.com", "Namecheap", "https://ap.www.namecheap.com"},
		{".googledomains.com", "Google Cloud or Squarespace", ""},
		{".digitalocean.com", "DigitalOcean", "https://cloud.digitalocean.com/networking/domains"},
		{".vercel-dns.com", "Vercel", "https://vercel.com/dashboard/domains"},
		{".porkbun.com", "Porkbun", "https://porkbun.com/account/domainsSpeedy"},
		{".gandi.net", "Gandi", "https://admin.gandi.net"},
		{".azure-dns.", "Azure DNS", "https://portal.azure.com"},
		{".hetzner.", "Hetzner", ""},
		{".ovh.net", "OVH", ""},
		{".dnsimple.com", "DNSimple", "https://dnsimple.com/dashboard"},
		{".linode.com", "Linode", "https://cloud.linode.com/domains"},
		{".name.com", "Name.com", "https://www.name.com/account/domain"},
		{".dns-parking.com", "Hostinger", "https://hpanel.hostinger.com/domains"},
		{".wixdns.net", "Wix", "https://manage.wix.com/account/domains"},
		{".ui-dns.", "IONOS", ""},
		{".nsone.net", "NS1 or Netlify", ""},
	} {
		for _, s := range servers {
			if strings.Contains(strings.ToLower(s), p.in) {
				return p.name, p.url
			}
		}
	}
	return "", ""
}
