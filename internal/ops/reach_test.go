package ops

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"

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
		"web is closed":    {hosts{here}, site{at: here, err: errors.New("refused")}, says(hello), 1, "Open ports 80 and 443"},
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
