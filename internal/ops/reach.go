package ops

import (
	"bufio"
	"context"
	"crypto/tls"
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
}

// Name is whether the server's name points at it.
func (r Reach) Name(ctx context.Context, cfg config.Config) Step {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	s := Step{ID: "name", Title: "Public name"}
	here, known := publicAddress(ctx, r.Web)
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

// All is the name, and whether the server that's running answers there. A computer that isn't reached directly only has
// a web address to look at.
func (r Reach) All(ctx context.Context, cfg config.Config) []Step {
	if cfg.ViaResend {
		mail := Step{ID: "mail", Title: "Incoming mail", Done: true, Now: "comes through Resend, so no port has to be open"}
		if cfg.Private() {
			return []Step{{ID: "https", Title: "Web address", Done: true, Now: cfg.BaseURL + ", on this computer only"}, mail}
		}
		web := r.https(ctx, cfg)
		if !web.Done {
			web.Do = "In Cloudflare, open the tunnel and check that it's connected, and that it has " + cfg.Hostname + " as a public hostname, for http://copyroom:8080. To see what the tunnel says: docker compose logs tunnel"
		}
		return []Step{web, mail}
	}
	steps := make([]Step, 3)
	var wg sync.WaitGroup
	for i, check := range []func(context.Context, config.Config) Step{r.Name, r.https, r.mail} {
		wg.Go(func() { steps[i] = check(ctx, cfg) })
	}
	wg.Wait()
	return steps
}

func (r Reach) https(ctx context.Context, cfg config.Config) Step {
	s := Step{ID: "https", Title: "Web address"}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", cfg.BaseURL+"/healthz", nil)
	if err != nil {
		s.Now, s.Do = err.Error(), "Correct COPYROOM_BASE_URL."
		return s
	}
	res, err := r.Web.Do(req)
	if err == nil {
		res.Body.Close()
		if res.StatusCode == 200 {
			s.Done, s.Now = true, cfg.BaseURL+" answers"
			return s
		}
		s.Now = cfg.BaseURL + " answers with " + res.Status
		s.Do = "Something else may be answering there. If you use a web server of your own, have it pass requests to CopyRoom on port 8080."
		return s
	}
	var alert tls.AlertError
	var bad *tls.CertificateVerificationError
	if errors.As(err, &bad) || errors.As(err, &alert) || strings.Contains(err.Error(), "tls: ") {
		s.Now = cfg.BaseURL + " has no certificate yet"
		s.Do = "It's made once ports 80 and 443 can be reached from the internet, and there's no AAAA record that points elsewhere. To see why it isn't: docker compose logs https"
		return s
	}
	s.Now = "can't connect to " + cfg.BaseURL
	s.Do = "Open ports 80 and 443 in the server's firewall, and at your host if it has one too."
	return s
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
