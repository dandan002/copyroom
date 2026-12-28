package outbound

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/emersion/go-smtp"

	"github.com/dandan002/mailsend/internal/store"
)

// world is mail servers by address, and the DNS that leads to them.
type world struct {
	mu    sync.Mutex
	mx    map[string][]*net.MX
	a     map[string]string
	ptr   map[string][]string
	at    map[string]string // where an address's port 25 really is
	tried []string
}

func missing(name string) error {
	return &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
}
func (w *world) LookupMX(_ context.Context, name string) ([]*net.MX, error) {
	name = strings.TrimSuffix(name, ".")
	if name == "broken.example" {
		return nil, &net.DNSError{Err: "server misbehaving", Name: name, IsTemporary: true}
	}
	if mx, ok := w.mx[name]; ok {
		return mx, nil
	}
	return nil, missing(name)
}
func (w *world) LookupIPAddr(_ context.Context, name string) ([]net.IPAddr, error) {
	if ip, ok := w.a[strings.TrimSuffix(name, ".")]; ok {
		return []net.IPAddr{{IP: net.ParseIP(ip)}}, nil
	}
	return nil, missing(name)
}
func (w *world) LookupHost(_ context.Context, name string) ([]string, error) {
	if ip, ok := w.a[name]; ok {
		return []string{ip}, nil
	}
	return nil, missing(name)
}
func (w *world) LookupAddr(_ context.Context, ip string) ([]string, error) {
	if names, ok := w.ptr[ip]; ok {
		return names, nil
	}
	return nil, missing(ip)
}
func (w *world) dial(ctx context.Context, network, address string) (net.Conn, error) {
	w.mu.Lock()
	w.tried = append(w.tried, address)
	w.mu.Unlock()
	if to, ok := w.at[address]; ok {
		return (&net.Dialer{}).DialContext(ctx, network, to)
	}
	return nil, errors.New("connection refused")
}

// inbox is a mail server that keeps what it's given.
type inbox struct {
	mu     sync.Mutex
	got    []string
	secure bool
	hello  string
	answer map[string]int
	banner int // refuses everyone at hello
}
type visit struct {
	*inbox
	to []string
}

func (b *inbox) NewSession(c *smtp.Conn) (smtp.Session, error) {
	if b.banner != 0 {
		return nil, &smtp.SMTPError{Code: b.banner, EnhancedCode: smtp.EnhancedCode{5, 7, 1}, Message: "we don't know you"}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	_, b.secure = c.TLSConnectionState()
	b.hello = c.Hostname()
	return &visit{inbox: b}, nil
}
func (v *visit) Reset()                               {}
func (v *visit) Logout() error                        { return nil }
func (v *visit) Mail(string, *smtp.MailOptions) error { return nil }
func (v *visit) Rcpt(to string, _ *smtp.RcptOptions) error {
	if c := v.answer[to]; c != 0 {
		return &smtp.SMTPError{Code: c, EnhancedCode: smtp.NoEnhancedCode, Message: "no"}
	}
	v.to = append(v.to, to)
	return nil
}
func (v *visit) Data(r io.Reader) error {
	io.Copy(io.Discard, r)
	v.mu.Lock()
	defer v.mu.Unlock()
	v.got = append(v.got, v.to...)
	return nil
}

func (w *world) serve(t *testing.T, ip string, b *inbox, conf *tls.Config) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := smtp.NewServer(b)
	srv.TLSConfig = conf
	srv.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, slog.LevelDebug)
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close() })
	w.at[ip+":25"] = l.Addr().String()
}

func TestDeliver(t *testing.T) {
	web := httptest.NewTLSServer(nil)
	defer web.Close()
	signed := &tls.Config{Certificates: web.TLS.Certificates}
	w := &world{at: map[string]string{}, a: map[string]string{}, mx: map[string][]*net.MX{
		"tls.example":     {{Host: "second.tls.example.", Pref: 20}, {Host: "first.tls.example.", Pref: 10}},
		"plain.example":   {{Host: "mx.plain.example.", Pref: 1}},
		"badtls.example":  {{Host: "mx.badtls.example.", Pref: 1}},
		"none.example":    {{Host: ".", Pref: 0}},
		"inside.example":  {{Host: "mx.inside.example.", Pref: 1}},
		"down.example":    {{Host: "mx.down.example.", Pref: 1}},
		"blocks.example":  {{Host: "mx.blocks.example.", Pref: 1}},
		"here.example":    {{Host: "Mail.A.example.", Pref: 1}},
		"standby.example": {{Host: "mail.a.example.", Pref: 20}, {Host: "mx.down.example.", Pref: 10}},
		"six.example":     {{Host: "mx.six.example.", Pref: 1}},
	}}
	for name, ip := range map[string]string{"first.tls.example": "203.0.113.1", "second.tls.example": "203.0.113.2", "mx.plain.example": "203.0.113.3", "mx.badtls.example": "203.0.113.4", "mx.inside.example": "10.0.0.5", "mx.down.example": "203.0.113.6", "mx.blocks.example": "203.0.113.7", "itself.example": "203.0.113.8", "mx.six.example": "2606:4700::1"} {
		w.a[name] = ip
	}
	second, plain, badTLS, blocks, itself, own := &inbox{answer: map[string]int{"never@tls.example": 550, "later@tls.example": 450}}, &inbox{}, &inbox{}, &inbox{banner: 554}, &inbox{}, &inbox{}
	// The first of its two servers is down.
	w.serve(t, "203.0.113.2", second, signed)
	w.serve(t, "203.0.113.3", plain, nil)
	w.serve(t, "203.0.113.4", badTLS, &tls.Config{Certificates: web.TLS.Certificates, MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS10})
	w.serve(t, "203.0.113.7", blocks, nil)
	w.serve(t, "203.0.113.8", itself, nil)
	w.serve(t, "self", own, nil)
	w.at["here:2525"] = w.at["self:25"]

	s := New("mail.a.example", Direct{Self: "here:2525", DNS: w, Dial: w.dial}, nil, nil, slog.New(slog.DiscardHandler))
	job := store.Job{From: "bot@a.example", Raw: []byte("Subject: x\r\n\r\nx\r\n"), Rcpts: []string{
		"ana@tls.example", "never@tls.example", "later@tls.example", "bo@plain.example", "cy@badtls.example", "di@none.example", "ed@inside.example",
		"flo@down.example", "gus@blocks.example", "hal@itself.example", "ida@here.example", "jo@nowhere.example", "kai@broken.example", "lee@standby.example", "mo@six.example"}}
	res, retry := s.deliver(context.Background(), job)
	slices.Sort(res.Accepted)
	slices.Sort(retry)
	if want := []string{"ana@tls.example", "bo@plain.example", "cy@badtls.example", "hal@itself.example", "ida@here.example"}; !slices.Equal(res.Accepted, want) {
		t.Errorf("accepted %v", res.Accepted)
	}
	if want := []string{"flo@down.example", "kai@broken.example", "later@tls.example", "lee@standby.example"}; !slices.Equal(retry, want) || res.Error == "" {
		t.Errorf("to retry %v, %q", retry, res.Error)
	}
	refused := map[string]string{}
	for _, r := range res.Refused {
		refused[r.Rcpt] = r.Why
	}
	for to, why := range map[string]string{
		"never@tls.example": "second.tls.example said: SMTP error 550", "di@none.example": "none.example doesn't take mail", "ed@inside.example": "private network",
		"gus@blocks.example": "mx.blocks.example said: SMTP error 554", "jo@nowhere.example": "no mail server at nowhere.example", "mo@six.example": "no IPv4 address",
	} {
		if !strings.Contains(refused[to], why) {
			t.Errorf("%s: %q", to, refused[to])
		}
		delete(refused, to)
	}
	if len(refused) > 0 {
		t.Errorf("also refused %v", refused)
	}
	if !second.secure || plain.secure || badTLS.secure || second.hello != "mail.a.example" || plain.hello != "mail.a.example" {
		t.Errorf("encrypted: %v %v %v, called %q and %q", second.secure, plain.secure, badTLS.secure, second.hello, plain.hello)
	}
	if res.ProviderID != nil {
		t.Error("a mail server's answer was taken for a relay's id")
	}
	for _, a := range w.tried {
		if strings.HasPrefix(a, "10.") {
			t.Error("connected to a private address")
		}
	}
}

// greeter is a mail server's first words, as Gmail says them.
func greeter(t *testing.T, sees string) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			io.WriteString(c, "220 mx ESMTP\r\n")
			c.Read(make([]byte, 512))
			io.WriteString(c, "250-mx at your service, ["+sees+"]\r\n250 STARTTLS\r\n")
			c.Close()
		}
	}()
	return l.Addr().String()
}

func TestCheckDirect(t *testing.T) {
	fresh := func() *world {
		return &world{
			mx: map[string][]*net.MX{"gmail.com": {{Host: "mx.gmail.example."}}}, at: map[string]string{"203.0.113.20:25": greeter(t, "203.0.113.9")},
			a: map[string]string{"mail.a.example": "203.0.113.9", "mx.gmail.example": "203.0.113.20"}, ptr: map[string][]string{"203.0.113.9": {"Mail.A.example."}},
		}
	}
	for name, c := range map[string]struct {
		host   string
		change func(*world)
		want   map[string]string
	}{
		"right":        {want: map[string]string{}},
		"no name":      {host: "localhost", want: map[string]string{"name": "needs a public name", "reverse": "doesn't point there"}},
		"no address":   {change: func(w *world) { delete(w.a, "mail.a.example") }, want: map[string]string{"name": "Add an A record", "reverse": "doesn't point there"}},
		"blocked":      {change: func(w *world) { clear(w.at) }, want: map[string]string{"port": "blocks outgoing port 25"}},
		"leaves apart": {change: func(w *world) { w.a["mail.a.example"] = "203.0.113.10" }, want: map[string]string{"reverse": "Mail leaves from 203.0.113.9"}},
		"no reverse":   {change: func(w *world) { clear(w.ptr) }, want: map[string]string{"reverse": "Set the reverse DNS of 203.0.113.9 to mail.a.example"}},
		"the host's":   {change: func(w *world) { w.ptr["203.0.113.9"] = []string{"static-9.host.example."} }, want: map[string]string{"reverse": "Set the reverse DNS"}},
	} {
		w := fresh()
		if c.change != nil {
			c.change(w)
		}
		if c.host == "" {
			c.host = "mail.a.example"
		}
		s := New(c.host, Direct{DNS: w, Dial: w.dial}, nil, nil, slog.New(slog.DiscardHandler))
		for _, step := range DirectChecks {
			p := s.CheckDirect(context.Background(), w, step.ID)
			if want := c.want[step.ID]; (p == nil) != (want == "") || p != nil && !strings.Contains(p.Text, want) {
				t.Errorf("%s, %s: got %+v", name, step.ID, p)
			}
		}
	}
}
