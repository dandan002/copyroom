package outbound

import (
	"bufio"
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/textproto"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/emersion/go-smtp"

	"github.com/dandan002/copyroom/internal/netaddr"
	"github.com/dandan002/copyroom/internal/store"
)

const (
	// How many of a domain's mail servers to try, and addresses of each, before leaving it for later.
	maxServers, maxAddresses = 5, 2
	// How long a server has to say hello. Some keep strangers waiting on purpose.
	helloFor = time.Minute
	// One domain's share of the time an email has, so the rest can still be recorded.
	domainFor = 4 * time.Minute
)

// Direct is what delivering without a relay needs.
type Direct struct {
	// Self is where this server takes in mail. Its own is brought there, as many networks don't let a server reach
	// itself by its public address.
	Self string
	// DNS and Dial are the system's when nil.
	DNS interface {
		LookupMX(ctx context.Context, name string) ([]*net.MX, error)
		LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
	}
	Dial func(ctx context.Context, network, address string) (net.Conn, error)
}

func (d Direct) orUsual() Direct {
	if d.DNS == nil {
		d.DNS = net.DefaultResolver
	}
	if d.Dial == nil {
		d.Dial = (&net.Dialer{Timeout: 15 * time.Second}).DialContext
	}
	return d
}

// final is a reason trying again won't help.
type final string

func (f final) Error() string { return string(f) }

// deliver brings an email to the mail servers of everyone it's for, all domains at once.
func (s *Sender) deliver(ctx context.Context, job store.Job) (res store.Outcome, retry []string) {
	byDomain := map[string][]string{}
	for _, to := range job.Rcpts {
		domain := strings.ToLower(to[strings.LastIndex(to, "@")+1:])
		byDomain[domain] = append(byDomain[domain], to)
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for domain, rcpts := range byDomain {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(ctx, domainFor)
			defer cancel()
			r, again := s.toDomain(ctx, domain, job.From, rcpts, job.Raw)
			mu.Lock()
			defer mu.Unlock()
			res.Accepted, res.Refused, retry = append(res.Accepted, r.Accepted...), append(res.Refused, r.Refused...), append(retry, again...)
			res.Error = cmp.Or(res.Error, r.Error)
		})
	}
	wg.Wait()
	return res, retry
}

func (s *Sender) toDomain(ctx context.Context, domain, from string, rcpts []string, raw []byte) (res store.Outcome, retry []string) {
	c, name, err := s.reach(ctx, domain)
	if err != nil {
		var f final
		if !errors.As(err, &f) && !permanent(err) {
			return store.Outcome{Error: err.Error()}, rcpts
		}
		for _, to := range rcpts {
			res.Refused = append(res.Refused, store.Refusal{Rcpt: to, Why: err.Error()})
		}
		return res, nil
	}
	defer c.Close()
	res, retry, _ = hand(c, from, rcpts, raw, func(err error) string { return said(name, err).Error() })
	c.CommandTimeout = 5 * time.Second
	c.Quit()
	return res, retry
}

// said is an error with the server it came from, in words the dashboard knows.
func said(server string, err error) error {
	var e *smtp.SMTPError
	if errors.As(err, &e) {
		return fmt.Errorf("%s said: %w", server, err)
	}
	return fmt.Errorf("the connection to %s failed: %w", server, err)
}

// reach connects to the first of a domain's mail servers that will talk.
func (s *Sender) reach(ctx context.Context, domain string) (c *smtp.Client, name string, err error) {
	servers, self, err := s.servers(ctx, domain)
	if err != nil {
		return nil, "", err
	}
	if self {
		c, err := s.greet(ctx, s.direct.Self, s.host)
		return c, s.host, err
	}
	// Only when every server says no for good is it a no.
	var temporary, forGood error
	failed := func(err error) {
		var f final
		if errors.As(err, &f) || permanent(err) {
			forGood = cmp.Or(forGood, err)
		} else {
			temporary = cmp.Or(temporary, err)
		}
	}
	for _, server := range servers {
		ips, err := s.addresses(ctx, server)
		if err != nil {
			failed(err)
			continue
		}
		for _, ip := range ips {
			c, err := s.greet(ctx, net.JoinHostPort(ip.String(), "25"), server)
			if err == nil {
				return c, server, nil
			}
			failed(err)
		}
	}
	return nil, "", cmp.Or(temporary, forGood)
}

// servers is a domain's mail servers, best first, or whether this is the one.
func (s *Sender) servers(ctx context.Context, domain string) (servers []string, self bool, err error) {
	mxs, err := s.direct.DNS.LookupMX(ctx, domain+".")
	var e *net.DNSError
	if len(mxs) == 0 {
		if err != nil && !(errors.As(err, &e) && e.IsNotFound) {
			return nil, false, fmt.Errorf("couldn't look up the mail servers of %s: %w", domain, err)
		}
		// Without any, a domain is its own.
		return []string{domain}, false, nil
	}
	mxs = slices.Clone(mxs)
	slices.SortStableFunc(mxs, func(a, b *net.MX) int { return cmp.Compare(a.Pref, b.Pref) })
	for _, mx := range mxs {
		host := strings.ToLower(strings.TrimSuffix(mx.Host, "."))
		if host == strings.ToLower(s.host) {
			if mx.Pref == mxs[0].Pref {
				return nil, true, nil
			}
			// Those further down would only pass it back here.
			break
		}
		if host != "" {
			servers = append(servers, host)
		}
	}
	if len(servers) == 0 {
		return nil, false, final(domain + " doesn't take mail")
	}
	return servers[:min(len(servers), maxServers)], false, nil
}

// addresses is where a mail server is. Only IPv4: big providers refuse IPv6 without reverse DNS of its own, which is
// often missing.
func (s *Sender) addresses(ctx context.Context, server string) ([]netip.Addr, error) {
	found, err := s.direct.DNS.LookupIPAddr(ctx, server+".")
	var e *net.DNSError
	if errors.As(err, &e) && e.IsNotFound {
		return nil, final("there's no mail server at " + server)
	}
	if err != nil {
		return nil, fmt.Errorf("couldn't look up %s: %w", server, err)
	}
	var out []netip.Addr
	private := false
	for _, a := range found {
		ip, _ := netip.AddrFromSlice(a.IP)
		if ip = ip.Unmap(); !ip.Is4() {
			continue
		}
		// Whoever a recipient's domain belongs to chose this address, and it mustn't lead into the network this is on.
		if !netaddr.Public(ip) {
			private = true
			continue
		}
		out = append(out, ip)
	}
	switch {
	case len(out) > 0:
		return out[:min(len(out), maxAddresses)], nil
	case private:
		return nil, final("the mail server " + server + " is on a private network")
	}
	return nil, final("the mail server " + server + " has no IPv4 address")
}

// greet connects to a mail server and says hello, encrypted if it can be.
func (s *Sender) greet(ctx context.Context, address, name string) (*smtp.Client, error) {
	conn, _, err := s.open(ctx, address, name, true)
	var failed tlsFailed
	if errors.As(err, &failed) {
		// It offers encryption that doesn't work. Mail still goes without, as it does to servers that don't offer it.
		conn, _, err = s.open(ctx, address, name, false)
	}
	if err != nil {
		return nil, said(name, err)
	}
	c := smtp.NewClient(conn)
	if err := c.Hello(s.host); err != nil {
		c.Close()
		return nil, said(name, err)
	}
	return c, nil
}

type tlsFailed struct{ error }

// open connects to a mail server, and starts encrypting if it offers to. It also returns the server's answer to hello.
// The library does this too, but first says it's called localhost, which servers hold against strangers.
func (s *Sender) open(ctx context.Context, address, name string, encrypt bool) (net.Conn, string, error) {
	raw, err := s.direct.Dial(ctx, "tcp", address)
	if err != nil {
		return nil, "", err
	}
	until, ok := ctx.Deadline()
	if !ok {
		until = time.Now().Add(domainFor)
	}
	raw.SetDeadline(earlier(time.Now().Add(helloFor), until))
	fail := func(err error) (net.Conn, string, error) {
		raw.Close()
		return nil, "", err
	}
	in := bufio.NewReader(io.LimitReader(raw, 64<<10))
	text := textproto.NewReader(in)
	ask := func(want int, line string) (string, error) {
		if line != "" {
			if _, err := io.WriteString(raw, line+"\r\n"); err != nil {
				return "", err
			}
		}
		_, msg, err := text.ReadResponse(want)
		var e *textproto.Error
		if errors.As(err, &e) {
			err = &smtp.SMTPError{Code: e.Code, EnhancedCode: smtp.NoEnhancedCode, Message: e.Msg}
		}
		return msg, err
	}
	if _, err := ask(220, ""); err != nil {
		return fail(err)
	}
	// One too old for this hello gets the older one from the library.
	hello, err := ask(250, "EHLO "+s.host)
	var refused *smtp.SMTPError
	if err != nil && !errors.As(err, &refused) {
		return fail(err)
	}
	var conn net.Conn = raw
	if encrypt && slices.ContainsFunc(strings.Split(hello, "\n"), func(l string) bool { return strings.EqualFold(strings.TrimSpace(l), "STARTTLS") }) {
		if _, err := ask(220, "STARTTLS"); err != nil {
			return fail(tlsFailed{err})
		}
		if in.Buffered() > 0 {
			return fail(tlsFailed{errors.New("it said more than it should before encrypting")})
		}
		// Whose certificate it is isn't checked: many mail servers sign their own, and the alternative is no encryption.
		secure := tls.Client(raw, &tls.Config{ServerName: name, InsecureSkipVerify: true})
		if err := secure.HandshakeContext(ctx); err != nil {
			return fail(tlsFailed{err})
		}
		conn = secure
	}
	return &opened{Conn: conn, first: strings.NewReader("220 hello\r\n"), until: until}, hello, nil
}

// opened is a connection past its greeting, for a library that expects to read one, and that can't be kept open for
// longer than there is.
type opened struct {
	net.Conn
	first *strings.Reader
	until time.Time
}

func (c *opened) Read(b []byte) (int, error) {
	if c.first.Len() > 0 {
		return c.first.Read(b)
	}
	return c.Conn.Read(b)
}

func (c *opened) SetDeadline(t time.Time) error { return c.Conn.SetDeadline(earlier(t, c.until)) }

// earlier is the first of two times, of which t may be none.
func earlier(t, until time.Time) time.Time {
	if t.IsZero() || t.After(until) {
		return until
	}
	return t
}
