package ops

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dandan002/copyroom/internal/config"
)

type hosts []string

func (h hosts) LookupHost(context.Context, string) ([]string, error) {
	if len(h) == 0 {
		return nil, &net.DNSError{IsNotFound: true}
	}
	return h, nil
}

// site answers for the server and for the page that says where requests come from.
type site struct {
	at     string // where this server is, if that can be found out
	status int
	err    error
}

func (s site) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.String() == whereAmI {
		if s.at == "" {
			return nil, errors.New("no answer")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(s.at + "\n"))}, nil
	}
	if s.err != nil {
		return nil, s.err
	}
	return &http.Response{StatusCode: s.status, Status: http.StatusText(s.status), Body: http.NoBody}, nil
}

func TestReach(t *testing.T) {
	cfg := config.Config{Hostname: "mail.acme.com", BaseURL: "https://mail.acme.com"}
	says := func(hello string) func(context.Context, string, string) (net.Conn, error) {
		return func(_ context.Context, _, address string) (net.Conn, error) {
			if address != "mail.acme.com:25" {
				t.Errorf("connected to %s", address)
			}
			a, b := net.Pipe()
			go func() { io.WriteString(b, hello); b.Close() }()
			return a, nil
		}
	}
	refuses := func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("refused") }
	const here, hello = "203.0.113.9", "220 mail.acme.com ESMTP Service Ready\r\n"
	good := site{at: here, status: 200}
	for name, c := range map[string]struct {
		names hosts
		web   site
		dial  func(context.Context, string, string) (net.Conn, error)
		step  int
		want  string // what's said about the step that's wrong. Without it, all is well
	}{
		"all well":         {hosts{here}, good, says(hello), 0, ""},
		"with IPv6":        {hosts{"2001:db8::1", here}, good, says(hello), 0, ""},
		"address unknown":  {hosts{here}, site{status: 200}, says(hello), 0, ""},
		"no record":        {nil, good, says(hello), 0, "address, 203.0.113.9."},
		"IPv6 alone":       {hosts{"2001:db8::1"}, good, says(hello), 0, "add an A record"},
		"somewhere else":   {hosts{"198.51.100.7"}, good, says(hello), 0, "Change its A record to 203.0.113.9"},
		"two places":       {hosts{here, "198.51.100.7"}, good, says(hello), 0, "nothing else"},
		"no certificate":   {hosts{here}, site{at: here, err: &tls.CertificateVerificationError{Err: errors.New("unknown")}}, says(hello), 1, "certificate"},
		"web is closed":    {hosts{here}, site{at: here, err: errors.New("refused")}, says(hello), 1, "Open port 443"},
		"another website":  {hosts{here}, site{at: here, status: 404}, says(hello), 1, "web server of your own"},
		"mail is closed":   {hosts{here}, good, refuses, 2, "Open port 25"},
		"another's server": {hosts{here}, good, says("220 mx.elsewhere.net ESMTP\r\n"), 2, "Stop the other mail server"},
		"says nothing":     {hosts{here}, good, says(""), 2, "Stop the other mail server"},
	} {
		steps := Reach{Web: &http.Client{Transport: c.web}, Names: c.names, Dial: c.dial}.All(context.Background(), cfg)
		for i, s := range steps {
			wrong := c.want != "" && i == c.step
			if s.Done == wrong || s.Done != (s.Do == "") || s.Now == "" || wrong && !strings.Contains(s.Now+" "+s.Do, c.want) {
				t.Errorf("%s: %+v", name, s)
			}
		}
	}
}

// Behind most home routers, the server's own address leads to the router from inside its network, and the check has
// to go by the certificate the web server in front has.
func TestReachFromInside(t *testing.T) {
	roots := x509.NewCertPool()
	// front is a web server with a certificate for example.com, made this long ago.
	front := func(age time.Duration) string {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		cert := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"example.com"}, NotBefore: time.Now().Add(-age), NotAfter: time.Now().Add(time.Hour)}
		raw, err := x509.CreateCertificate(rand.Reader, cert, cert, key.Public(), key)
		if err != nil {
			t.Fatal(err)
		}
		if cert, err = x509.ParseCertificate(raw); err != nil {
			t.Fatal(err)
		}
		roots.AddCert(cert)
		s := httptest.NewUnstartedServer(http.NotFoundHandler())
		s.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{raw}, PrivateKey: key}}}
		s.StartTLS()
		t.Cleanup(s.Close)
		return s.Listener.Addr().String()
	}
	fresh, old := front(23*time.Hour), front(25*time.Hour)
	router := &x509.Certificate{Subject: pkix.Name{Organization: []string{"ARRIS Group Inc."}, CommonName: "localhost.localdomain"}}
	routerAnswers := &tls.CertificateVerificationError{UnverifiedCertificates: []*x509.Certificate{router}, Err: errors.New("broken key size")}

	const here = "203.0.113.9"
	for name, c := range map[string]struct {
		host   string // the server's name
		web    site
		local  string
		mail   bool // whether port 25 answers at the address
		unsure bool
		want   string // what's said about the web address
	}{
		"router's certificate": {"example.com", site{at: here, err: routerAnswers}, old, false, true, "your router (ARRIS Group Inc.)"},
		"router refuses":       {"example.com", site{at: here, err: errors.New("refused")}, fresh, false, true, "leads to your router instead"},
		"router speaks http":   {"example.com", site{at: here, err: errors.New("http: server gave HTTP response to HTTPS client")}, old, false, true, "leads to your router instead"},
		// The ports may have been closed since.
		"nothing answers":      {"example.com", site{at: here, err: errors.New("refused")}, old, false, false, "./setup.sh --anyway"},
		"only mail answers":    {"example.com", site{at: here, err: errors.New("refused")}, old, true, false, "Either port 443 is closed"},
		"no certificate yet":   {"mail.acme.com", site{at: here, err: routerAnswers}, fresh, false, false, "no certificate yet"},
		"nothing in front":     {"example.com", site{at: here, err: errors.New("refused")}, "", false, false, "Open port 443"},
		"loops back after all": {"example.com", site{at: here, status: 200}, old, true, false, "answers"},
	} {
		cfg := config.Config{Hostname: c.host, BaseURL: "https://" + c.host}
		dial := func(ctx context.Context, network, address string) (net.Conn, error) {
			if address == c.local {
				return (&net.Dialer{}).DialContext(ctx, network, address)
			}
			if !c.mail {
				return nil, errors.New("refused")
			}
			a, b := net.Pipe()
			go func() { io.WriteString(b, "220 "+c.host+" ESMTP\r\n"); b.Close() }()
			return a, nil
		}
		steps := Reach{Web: &http.Client{Transport: c.web}, Names: hosts{here}, Dial: dial, Local: c.local, Roots: roots}.All(context.Background(), cfg)
		web, mail := steps[1], steps[2]
		if !strings.Contains(web.Now+" "+web.Do, c.want) || web.Unsure != c.unsure || web.Done != (c.unsure || c.want == "answers") {
			t.Errorf("%s: web address %+v", name, web)
		}
		// Port 25 can't be told from inside either, so it isn't held against the server.
		if c.unsure && (!mail.Done || !mail.Unsure || mail.Do != "") || !c.unsure && !c.mail && mail.Done || c.mail && !mail.Done {
			t.Errorf("%s: incoming mail %+v", name, mail)
		}
	}
}
