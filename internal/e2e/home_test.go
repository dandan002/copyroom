package e2e

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/dandan002/copyroom/internal/ops"
)

// Behind most home routers, the computer CopyRoom runs on can't reach its public name, so it's used at localhost there.
func TestOnTheServerItself(t *testing.T) {
	e := start(t, nil)
	link, err := ops.LoginLink(context.Background(), e.store, "")
	must(t, err)

	// A browser on the server itself, here at http://127.0.0.1, gets a session cookie it will keep there. Elsewhere, such
	// as through the proxy, it needs https. (Go's client says no origin.)
	for origin, want := range map[string]string{e.url: "copyroom=", "": "__Host-copyroom="} {
		link, err := ops.LoginLink(context.Background(), e.store, "")
		must(t, err)
		b := e.browser()
		// One left from a server that was set up again here before can't get in the way.
		at, _ := url.Parse(e.url)
		b.Jar.SetCookies(at, []*http.Cookie{{Name: "__Host-copyroom", Value: "from-before", Path: "/", Secure: true}})
		b.get(link)
		// The cookie comes with the answer that sends the browser on.
		b.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		var headers []string
		if origin != "" {
			headers = []string{"Origin", origin}
		}
		res, _ := b.open("POST", link, url.Values{}, headers...)
		b.CheckRedirect = nil
		cookie := strings.Join(res.Header.Values("Set-Cookie"), "\n")
		if !strings.HasPrefix(cookie, want) || strings.Contains(cookie, "Secure") != (want != "copyroom=") {
			t.Errorf("from %s: %s", origin, cookie)
		}
		has(t, b.get("/dashboard"), "Overview")
	}

	// An invite seen there says what an agent on the same computer uses. The test server is at 127.0.0.1.
	b := e.browser()
	b.get(link)
	b.post(link, nil)
	_, page := b.post("/dashboard/invites", url.Values{"domain": {e.domain.ID}, "uses": {"1"}, "days": {"1"}})
	has(t, page, "Read https://mail.a.example/llms.txt and sign up", "Read "+e.url+"/llms.txt and sign up",
		"On this computer, use "+e.url+" in place of https://mail.a.example.")

}
