package ops

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dandan002/copyroom/internal/config"
)

// Reach looks at whether the internet can find this server: that its name points here, that it answers there over
// https, and that mail comes in. It needs no database, so it can look at the name before anything's started.
type Reach struct {
	Web   *http.Client
	Names Names
	Dial  func(ctx context.Context, network, address string) (net.Conn, error)
	// Local is the web server in front of CopyRoom, as host:port, if there's one to ask. Behind most home routers, this
	// machine can't reach its own public address, but a certificate there shows the internet reached it to get one, at
	// least back then.
	Local string
	// Roots are the certificates to trust, or nil for the system's.
	Roots *x509.CertPool
}

// Name is whether the server's name points at it.
func (r Reach) Name(ctx context.Context, cfg config.Config) Step {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	s := Step{ID: "name", Title: "Public name"}
	here, known := PublicAddress(ctx, r.Web)
	ips, _ := r.Names.LookupHost(ctx, cfg.Hostname)
	var v4 []string
	for _, ip := range ips {
		if a, err := netip.ParseAddr(ip); err == nil && a.Unmap().Is4() {
			v4 = append(v4, a.Unmap().String())
		}
	}
	at := ""
	if known {
		at = ", " + here.String()
	}
	switch {
	case len(v4) == 0:
		s.Now = cfg.Hostname + " doesn't point anywhere yet"
		s.Do = "Where you manage its DNS, add an A record for " + cfg.Hostname + " with this server's public IP address" + at + ". At Cloudflare, set it to DNS only."
	case !known:
		s.Done, s.Now = true, cfg.Hostname+" points to "+strings.Join(v4, ", ")+". Make sure that's this server"
	case slices.ContainsFunc(v4, func(ip string) bool { return ip != here.String() }):
		s.Now = cfg.Hostname + " points to " + strings.Join(v4, ", ") + ", but this server is at " + here.String()
		s.Do = "Change its A record to " + here.String() + ", and nothing else. At Cloudflare, also set it to DNS only."
	default:
		s.Done, s.Now = true, cfg.Hostname+" points here"
	}
	return s
}

// All is the name, and whether the server that's running answers there.
func (r Reach) All(ctx context.Context, cfg config.Config) []Step {
	steps := make([]Step, 3)
	inside := false
	var wg sync.WaitGroup
	wg.Go(func() { steps[0] = r.Name(ctx, cfg) })
	wg.Go(func() { steps[1], inside = r.https(ctx, cfg) })
	wg.Go(func() { steps[2] = r.mail(ctx, cfg) })
	wg.Wait()
	// Port 25 at the same address leads to the same router.
	if inside && !steps[2].Done {
		steps[2] = Step{ID: "mail", Title: "Incoming mail", Done: true, Unsure: true,
			Now: "can't be checked from inside your network either. Email an agent from outside it to be sure your router passes port 25 on to this computer"}
	}
	return steps
}

// https is whether the server answers at its web address. Inside is whether that can't be told from here, because its
// address leads somewhere else from inside its own network.
func (r Reach) https(ctx context.Context, cfg config.Config) (s Step, inside bool) {
	s = Step{ID: "https", Title: "Web address"}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", cfg.BaseURL+"/healthz", nil)
	if err != nil {
		s.Now, s.Do = err.Error(), "Correct COPYROOM_BASE_URL."
		return s, false
	}
	res, err := r.Web.Do(req)
	if err == nil {
		res.Body.Close()
		if res.StatusCode == 200 {
			s.Done, s.Now = true, cfg.BaseURL+" answers"
			return s, false
		}
		s.Now = cfg.BaseURL + " answers with " + res.Status
		s.Do = "Something else may be answering there. If you use a web server of your own, have it pass requests to CopyRoom on port 8080."
		return s, false
	}
	since, certified := r.certified(ctx, req.URL.Hostname())
	other := answered(err)
	// When nothing answers, the ports may have been closed since the certificate was made, unless that was just now.
	if certified && (other || time.Since(since) < recent) {
		s.Done, s.Unsure = true, true
		s.Now = req.URL.Hostname() + " has its certificate, so the internet reached it. From inside your network, its address leads to " +
			answeredBy(err) + " instead, as it does with most home routers. To be sure, open " + cfg.BaseURL + "/healthz on a phone using mobile data"
		return s, true
	}
	if certified {
		s.Now = "nothing answers at " + cfg.BaseURL + " from here. Either port 443 is closed, or your router doesn't pass on connections from inside your network"
		s.Do = "Open " + cfg.BaseURL + "/healthz on a phone using mobile data. If it doesn't open, open port 443 in the server's firewall, and at your host or router. If it does, carry on with ./setup.sh --anyway"
		return s, false
	}
	if other {
		s.Now = cfg.BaseURL + " has no certificate yet"
		s.Do = "It's made once port 443 or port 80 can be reached from the internet, and there's no AAAA record that points elsewhere. To see why it isn't: docker compose logs https"
		return s, false
	}
	s.Now = "can't connect to " + cfg.BaseURL
	s.Do = "Open port 443 in the server's firewall, and at your host or router if it has one too. Port 80 helps, but isn't needed."
	return s, false
}

// recent is how new a certificate has to be to show that the internet can reach the server now.
const recent = 24 * time.Hour

// answered is whether something that isn't CopyRoom answered at the server's address, rather than nothing at all.
func answered(err error) bool {
	var alert tls.AlertError
	var bad *tls.CertificateVerificationError
	return errors.As(err, &bad) || errors.As(err, &alert) || strings.Contains(err.Error(), "tls: ") || strings.Contains(err.Error(), "server gave HTTP response")
}

// certified is whether the web server in front of CopyRoom has a trusted certificate for the name, and since when.
func (r Reach) certified(ctx context.Context, name string) (since time.Time, ok bool) {
	if r.Local == "" || r.Dial == nil {
		return since, false
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	c, err := r.Dial(ctx, "tcp", r.Local)
	if err != nil {
		return since, false
	}
	defer c.Close()
	t := tls.Client(c, &tls.Config{ServerName: name, RootCAs: r.Roots})
	if t.HandshakeContext(ctx) != nil {
		return since, false
	}
	return t.ConnectionState().PeerCertificates[0].NotBefore, true
}

// answeredBy is what answered at the server's address instead of it, as far as its certificate tells.
func answeredBy(err error) string {
	var bad *tls.CertificateVerificationError
	if errors.As(err, &bad) && len(bad.UnverifiedCertificates) > 0 {
		if o := bad.UnverifiedCertificates[0].Subject.Organization; len(o) > 0 && strings.TrimSpace(o[0]) != "" {
			return "your router (" + strings.TrimSpace(o[0]) + ")"
		}
	}
	return "your router"
}

func (r Reach) mail(ctx context.Context, cfg config.Config) Step {
	s := Step{ID: "mail", Title: "Incoming mail"}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	c, err := r.Dial(ctx, "tcp", net.JoinHostPort(cfg.Hostname, "25"))
	if err != nil {
		s.Now = "can't connect to port 25 of " + cfg.Hostname
		s.Do = "Open port 25 in the server's firewall, and at your host. Some hosts only open it when asked."
		return s
	}
	defer c.Close()
	end, _ := ctx.Deadline()
	c.SetDeadline(end)
	hello, _ := bufio.NewReader(io.LimitReader(c, 1000)).ReadString('\n')
	if !strings.HasPrefix(hello, "220") || !strings.Contains(strings.ToLower(hello), cfg.Hostname) {
		s.Now = "something other than CopyRoom answers on port 25"
		s.Do = "Stop the other mail server, or check that " + cfg.Hostname + " points here."
		return s
	}
	// A firewall in front of the server doesn't always stand between it and itself.
	s.Done, s.Now = true, "port 25 answers here. Email an agent from outside to be sure your host lets mail in"
	return s
}
