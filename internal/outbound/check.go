package outbound

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Step is something that has to be right before this server can deliver mail itself.
type Step struct{ ID, Title string }

var DirectChecks = []Step{
	{"name", "Public name"},
	{"port", "Outgoing port 25"},
	{"reverse", "Reverse DNS"},
}

// Names looks up what this server is called.
type Names interface {
	LookupHost(ctx context.Context, name string) ([]string, error)
	LookupAddr(ctx context.Context, ip string) ([]string, error)
}

// Problem is why a check failed: what to do about it, and the detail.
type Problem struct{ Text, Detail string }

// Large providers to try connecting to. Nothing is sent.
var probes = []string{"gmail.com", "outlook.com"}

// CheckDirect does one of DirectChecks, and returns nil if it's right.
func (s *Sender) CheckDirect(ctx context.Context, dns Names, id string) *Problem {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	switch id {
	case "name":
		return s.checkName(ctx, dns)
	case "port":
		if _, err := s.probe(ctx); err != nil {
			return &Problem{"Can't reach other mail servers. Your host probably blocks outgoing port 25. Ask them to open it, or choose a sending service.", err.Error()}
		}
		return nil
	case "reverse":
		return s.checkReverse(ctx, dns)
	}
	return &Problem{Text: "There's no such check."}
}

func (s *Sender) checkName(ctx context.Context, dns Names) *Problem {
	if _, err := netip.ParseAddr(s.host); err == nil || !strings.Contains(s.host, ".") {
		return &Problem{Text: "This server needs a public name, like mail.example.com. Set MAILSEND_HOSTNAME and restart it."}
	}
	if ips, err := dns.LookupHost(ctx, s.host); !answeredHost(err) {
		return &Problem{"Couldn't look up " + s.host + ". Try again.", err.Error()}
	} else if len(ips) == 0 {
		return &Problem{Text: s.host + " has no IP address. Add an A record for this server."}
	}
	return nil
}

func (s *Sender) checkReverse(ctx context.Context, dns Names) *Problem {
	ips, err := dns.LookupHost(ctx, s.host)
	if !answeredHost(err) {
		return &Problem{"Couldn't look up " + s.host + ". Try again.", err.Error()}
	}
	ips = slices.DeleteFunc(slices.Clone(ips), func(ip string) bool { a, err := netip.ParseAddr(ip); return err != nil || !a.Is4() })
	// What others see mail come from. It's not always the address the name points to.
	from, err := s.probe(ctx)
	if err != nil || from == "" {
		if len(ips) == 0 {
			return &Problem{Text: s.host + " has no IPv4 address, so its reverse DNS can't be checked."}
		}
		from = ips[0]
	}
	if !slices.Contains(ips, from) {
		return &Problem{Text: "Mail leaves from " + from + ", but " + s.host + " doesn't point there. Change its A record to " + from + "."}
	}
	names, err := dns.LookupAddr(ctx, from)
	if !answeredHost(err) {
		return &Problem{"Couldn't look up the reverse DNS of " + from + ". Try again.", err.Error()}
	}
	names = slices.Clone(names)
	for i, n := range names {
		if names[i] = strings.TrimSuffix(n, "."); strings.EqualFold(names[i], s.host) {
			return nil
		}
	}
	p := &Problem{Text: "Set the reverse DNS of " + from + " to " + s.host + ". It's a setting at your host, not in your domain's DNS."}
	if len(names) > 0 {
		p.Detail = "It's " + strings.Join(names, ", ") + " now."
	}
	return p
}

// answeredHost is whether a lookup got an answer, even if that was that there's nothing.
func answeredHost(err error) bool {
	var e *net.DNSError
	return err == nil || errors.As(err, &e) && e.IsNotFound
}

var bracketed = regexp.MustCompile(`\[(\d+\.\d+\.\d+\.\d+)\]`)

// probe says hello to a large provider's mail server. Some answer with the address they see, which is returned.
func (s *Sender) probe(ctx context.Context) (from string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	type answer struct {
		from string
		err  error
	}
	answers := make(chan answer, len(probes))
	for _, domain := range probes {
		go func() {
			from, err := s.sayHello(ctx, domain)
			answers <- answer{from, err}
		}()
	}
	reached := false
	for range probes {
		a := <-answers
		if a.err != nil {
			err = a.err
			continue
		}
		if reached = true; a.from != "" {
			return a.from, nil
		}
	}
	if reached {
		err = nil
	}
	return "", err
}

func (s *Sender) sayHello(ctx context.Context, domain string) (string, error) {
	servers, _, err := s.servers(ctx, domain)
	if err != nil {
		return "", err
	}
	ips, err := s.addresses(ctx, servers[0])
	if err != nil {
		return "", err
	}
	conn, hello, err := s.open(ctx, net.JoinHostPort(ips[0].String(), "25"), servers[0], false)
	if err != nil {
		return "", said(servers[0], err)
	}
	conn.Close()
	if m := bracketed.FindStringSubmatch(hello); m != nil {
		return m[1], nil
	}
	return "", nil
}
