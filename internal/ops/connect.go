package ops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/dandan002/copyroom/internal/config"
	"github.com/dandan002/copyroom/internal/dns"
	"github.com/dandan002/copyroom/internal/relay"
	"github.com/dandan002/copyroom/internal/store"
)

// Zones is what has to be known about a domain's DNS before changing it.
type Zones interface {
	Names
	Zone(ctx context.Context, name string) (string, []string)
	LookupMXHosts(ctx context.Context, name string) ([]string, error)
}

// Doubt is a reason not to use a domain that whoever's adding it can overrule.
type Doubt struct {
	Text string
	// Instead is a name that would do, if there's one to suggest.
	Instead string
}

func (d Doubt) Error() string { return d.Text }

// Consider is whether there's something wrong with using a domain for agents. It's a Doubt if so.
func Consider(ctx context.Context, z Zones, hostname, typed string) error {
	name, err := domainName(typed)
	if err != nil {
		return err
	}
	hosts, err := z.LookupMXHosts(ctx, name)
	if zone, _ := z.Zone(ctx, name); zone == "" {
		if !dns.Answered(err) {
			return Doubt{Text: "Couldn't look up " + name + ", because DNS isn't answering. Try again in a moment."}
		}
		return Doubt{Text: "Can't find " + name + " in DNS. Check the spelling, and that you've registered it."}
	}
	for _, h := range hosts {
		h = strings.TrimSuffix(strings.ToLower(h), ".")
		if h == "" || h == hostname || hostname == "" && resendTakes(h) {
			continue
		}
		at := h
		if strings.HasSuffix(h, ".google.com") || strings.HasSuffix(h, ".googlemail.com") {
			at = "Google"
		} else if strings.HasSuffix(h, ".outlook.com") {
			at = "Microsoft"
		}
		return Doubt{Text: name + " already gets mail at " + at + ", and that would stop. Use a subdomain for your agents.", Instead: "agents." + name}
	}
	return nil
}

// resendTakes is whether a mail server is one of those Resend receives mail with.
func resendTakes(host string) bool {
	return strings.HasSuffix(host, ".rmta.net") || strings.HasPrefix(host, "inbound-smtp.") && strings.HasSuffix(host, ".amazonaws.com")
}

// Connected is what adding a domain's records did.
type Connected struct {
	Host    dns.Host
	Records []dns.Outcome
	// Service is the sending service that was told about the domain, and ServiceProblem why it couldn't be.
	Service        string
	ServiceProblem error
}

// OK is whether there's nothing left to do by hand.
func (c Connected) OK() bool {
	for _, r := range c.Records {
		if !r.OK() {
			return false
		}
	}
	return c.ServiceProblem == nil
}

// whereAmI answers with the address a request came from.
const whereAmI = "https://checkip.amazonaws.com"

// Connect adds every record a domain needs at its DNS provider, and the domain to the sending service if it can. The
// token is used for this and forgotten.
func Connect(ctx context.Context, web *http.Client, st *store.Store, z Zones, hostname string, sending config.Relay, d store.Domain, token, secret string) (Connected, error) {
	zone, servers := z.Zone(ctx, d.Name)
	host, ok := dns.HostOf(servers)
	c := Connected{Host: host}
	if !ok {
		name, _ := dns.Provider(servers)
		if name == "" {
			name = "this DNS provider"
		}
		return c, fmt.Errorf("records can't be added at %s automatically; add them there yourself", name)
	}
	var records []dns.Record
	for _, r := range dns.Records(d, hostname, sending) {
		// What SPF should say isn't known until there's a way to send.
		if sending.Enabled() || !strings.HasPrefix(r.Value, "v=spf1") {
			records = append(records, r)
		}
	}
	if r, ok := address(ctx, web, z, hostname, zone); ok {
		records = append(records, r)
	}
	// Whether the token works comes before anything is made elsewhere.
	var err error
	if c.Records, err = host.Add(ctx, web, token, secret, zone, records); err != nil {
		return c, err
	}
	if !relay.CanRegister(sending) {
		return c, nil
	}
	there, err := relay.Register(ctx, web, sending, d.Name, hostname == "")
	if err != nil {
		c.ServiceProblem = err
		return c, nil
	}
	theirs := slices.DeleteFunc(there.Records, func(r dns.Record) bool {
		return slices.ContainsFunc(records, func(had dns.Record) bool { return had.Type == r.Type && had.Name == r.Name && had.Value == r.Value })
	})
	more, err := host.Add(ctx, web, token, secret, zone, theirs)
	c.Records = append(c.Records, more...)
	for _, r := range more {
		if !r.OK() && err == nil {
			err = errors.New("some of the records Resend needs couldn't be added")
		}
	}
	if err == nil {
		err = there.Verify(ctx)
	}
	if err == nil {
		err = st.SetSetting(ctx, registered(d), []byte(sending.Host))
	}
	if c.ServiceProblem = err; err == nil {
		c.Service = relay.ServiceName(sending)
	}
	return c, nil
}

func registered(d store.Domain) string { return "registered:" + d.ID }

// Registered is whether Connect added this domain at the sending service in use.
func Registered(ctx context.Context, st *store.Store, sending config.Relay, d store.Domain) (bool, error) {
	at, err := st.Setting(ctx, registered(d))
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil && string(at) == sending.Host, err
}

// address is the record that points the server's name at it, if it's in the zone and points nowhere yet.
func address(ctx context.Context, web *http.Client, names Names, hostname, zone string) (dns.Record, bool) {
	if !strings.HasSuffix(hostname, "."+zone) && hostname != zone {
		return dns.Record{}, false
	}
	var e *net.DNSError
	if ips, err := names.LookupHost(ctx, hostname); len(ips) > 0 || err != nil && !(errors.As(err, &e) && e.IsNotFound) {
		return dns.Record{}, false
	}
	ip, ok := publicAddress(ctx, web)
	return dns.Record{Type: "A", Name: hostname, Value: ip.String(), Why: "points the server's name at it"}, ok
}

// publicAddress is where the internet sees this server's requests come from, if it can be found out.
func publicAddress(ctx context.Context, web *http.Client) (netip.Addr, bool) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", whereAmI, nil)
	if err != nil {
		return netip.Addr{}, false
	}
	res, err := web.Do(req)
	if err != nil {
		return netip.Addr{}, false
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 100))
	ip, err := netip.ParseAddr(strings.TrimSpace(string(raw)))
	return ip, err == nil && res.StatusCode == 200 && ip.Is4() && ip.IsGlobalUnicast() && !ip.IsPrivate()
}
