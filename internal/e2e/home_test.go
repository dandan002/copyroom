package e2e

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/dandan002/copyroom/internal/config"
	"github.com/dandan002/copyroom/internal/ops"
	"github.com/dandan002/copyroom/internal/store"
)

// A server that delivers mail itself says when it can't, on every page that would otherwise say all's well.
func TestSendingBlocked(t *testing.T) {
	e := start(t, func(c *config.Config) { c.Relay = config.Relay{} })
	ctx := context.Background()
	b := e.signedIn()
	e.dns.set("mx:gmail.com", "mx.gmail.example.")
	e.dns.set("a:mx.gmail.example", "203.0.113.50")
	e.dns.set("blocked", "yes")
	sending := func() ops.Step {
		cfg := config.Config{Hostname: "mail.a.example", BaseURL: "https://mail.a.example"}
		s, err := ops.Progress(ctx, e.store, cfg, e.sending.Get(), e.dns, e.domain.OrgID)
		must(t, err)
		for _, step := range s.Steps {
			if step.ID == "sending" {
				return step
			}
		}
		t.Fatal("no sending step")
		return ops.Step{}
	}
	if s := sending(); !s.Done {
		t.Errorf("before anyone looked: %+v", s)
	}

	// What the server finds when it looks is kept, whoever asked.
	if res, _ := b.post("/dashboard/sending", url.Values{"provider": {"direct"}}); res.StatusCode != 400 {
		t.Errorf("checking with port 25 blocked: %d", res.StatusCode)
	}
	has(t, b.get("/dashboard/sending"), "Mail can't go out yet. Outgoing port 25: Can&#39;t reach other mail servers")
	// While setting up, it's a step; once agents have joined, it's a warning.
	page := b.get("/dashboard")
	has(t, page, "Make sending work", "See why")
	// The page keeps itself up to date by each step's key, so each has one of its own.
	if keys := regexp.MustCompile(`<li data-key="([^"]+)"`).FindAllStringSubmatch(page, -1); len(keys) != 4 || keys[1][1] != "fix-sending" {
		t.Errorf("the steps are keyed %v", keys)
	}
	if s := sending(); s.Done || s.Do != "copyroom sending check" || !strings.Contains(s.Now, "outgoing port 25 needs a change") {
		t.Errorf("copyroom setup says %+v", s)
	}
	e.signUp("bot")
	page = b.get("/dashboard")
	has(t, page, "Mail can't go out from this server", "Outgoing port 25: Can&#39;t reach")
	if strings.Contains(page, "Make sending work") {
		t.Error("a server that's set up is told to set up sending")
	}

	// Without reverse DNS, only some mail servers refuse its mail.
	e.dns.mu.Lock()
	delete(e.dns.txt, "blocked")
	e.dns.mu.Unlock()
	b.post("/dashboard/sending", url.Values{"provider": {"direct"}})
	for _, path := range []string{"/dashboard", "/dashboard/sending"} {
		page := b.get(path)
		has(t, page, "Some mail may be refused", "Reverse DNS: ")
		if strings.Contains(page, "can't go out") {
			t.Errorf("%s says no mail can go out without reverse DNS", path)
		}
	}

	// Once it's fixed and looked at again, the warnings go.
	e.dns.set("ptr:203.0.113.9", "mail.a.example.")
	if res, _ := b.post("/dashboard/sending", url.Values{"provider": {"direct"}}); res.StatusCode != 200 {
		t.Errorf("checking once it's fixed: %d", res.StatusCode)
	}
	for _, path := range []string{"/dashboard", "/dashboard/sending"} {
		if page := b.get(path); strings.Contains(page, "can't go out") || strings.Contains(page, "may be refused") {
			t.Errorf("%s still says something's wrong", path)
		}
	}
	if s := sending(); !s.Done {
		t.Errorf("after it's fixed: %+v", s)
	}
}

// While setting up, a warning that some mail may be refused doesn't hold up the other steps.
func TestReverseDNSWhileSettingUp(t *testing.T) {
	e := start(t, func(c *config.Config) { c.Relay = config.Relay{} })
	b := e.signedIn()
	must(t, ops.SaveDirect(context.Background(), e.store, []ops.Step{{ID: "port", Title: "Outgoing port 25", Done: true}, {ID: "reverse", Title: "Reverse DNS", Do: "Set it."}}))
	page := b.get("/dashboard")
	has(t, page, "Some mail may be refused", "Reverse DNS: Set it.", "Set up CopyRoom", `<li data-key="invite" class="now">`)
	if strings.Contains(page, "Make sending work") || strings.Contains(page, "can't go out") {
		t.Error("missing reverse DNS is treated as if no mail can go out")
	}
}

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

	// The domain's page says whether its name points here.
	has(t, b.get("/dashboard/domains/"+e.domain.ID+"/records"), "mail.a.example points to 203.0.113.9, but this server is at 198.51.100.7")
	e.dns.set("a:mail.a.example", "198.51.100.7")
	has(t, b.get("/dashboard/domains/"+e.domain.ID+"/records"), "mail.a.example points here.")
}

// A sending service that takes mail from a domain has it set up, so the dashboard stops saying to set it up there.
func TestServiceTookMail(t *testing.T) {
	e := start(t, nil)
	ctx := context.Background()
	key := e.signUp("bot")
	if _, err := e.store.Setting(ctx, store.ServiceKey(e.domain.ID)); err == nil {
		t.Fatal("noted before any mail went")
	}
	e.ok("POST", "/v1/messages", key, obj{"to": "ana@x.example", "text": "x"})
	e.eventually("the service is noted", func() bool {
		at, err := e.store.Setting(ctx, store.ServiceKey(e.domain.ID))
		// The stand-in for SES is at 127.0.0.1.
		return err == nil && string(at) == "127.0.0.1"
	})
}
