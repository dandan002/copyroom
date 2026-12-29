package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dandan002/copyroom/internal/config"
	"github.com/dandan002/copyroom/internal/inbound"
	"github.com/dandan002/copyroom/internal/ops"
)

// resendIn is Resend's API for receiving mail, three emails to a page.
type resendIn struct {
	mu                  sync.Mutex
	offline, sendOnly   bool
	receiving, verified bool
	verifies, fetched   int
	mail                []waiting // newest first
	t                   *testing.T
}

type waiting struct {
	id   string
	at   time.Time
	to   []string
	bcc  []string // only named in the envelope
	auth obj
	raw  []byte
}

func (f *resendIn) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.offline {
		return nil, errors.New("no route to host")
	}
	raw := func(status int, b []byte) (*http.Response, error) {
		return &http.Response{StatusCode: status, Status: http.StatusText(status), Body: io.NopCloser(bytes.NewReader(b))}, nil
	}
	answer := func(status int, v any) (*http.Response, error) {
		b, _ := json.Marshal(v)
		return raw(status, b)
	}
	if r.URL.Host == "files.example" {
		if r.Header.Get("Authorization") != "" {
			f.t.Error("the API key went to another host")
		}
		for _, m := range f.mail {
			if r.URL.Path == "/"+m.id {
				f.fetched++
				return raw(200, m.raw)
			}
		}
		return raw(403, nil)
	}
	if r.URL.Host != "api.resend.com" || r.Header.Get("Authorization") != "Bearer re_full" {
		f.t.Errorf("asked %s", r.URL)
		return raw(403, nil)
	}
	if f.sendOnly {
		return answer(401, obj{"name": "restricted_api_key", "message": "restricted"})
	}
	status, can := "pending", "disabled"
	if f.verified {
		status = "verified"
	}
	records := []obj{{"record": "DKIM", "type": "TXT", "name": "resend._domainkey", "value": "p=KEY", "status": status}}
	if f.receiving {
		can = "enabled"
		records = append(records, obj{"record": "Receiving", "type": "MX", "name": "", "value": "receive.forge.rmta.net", "priority": 10, "status": status})
	}
	path := r.URL.Path
	switch {
	case r.Method == "GET" && path == "/domains":
		return answer(200, obj{"data": []obj{{"id": "d1", "name": "a.example"}}})
	case r.Method == "PATCH" && path == "/domains/d1":
		b, _ := io.ReadAll(r.Body)
		f.receiving = strings.Contains(string(b), `"receiving":"enabled"`)
		return answer(200, obj{"id": "d1"})
	case r.Method == "GET" && path == "/domains/d1":
		return answer(200, obj{"id": "d1", "name": "a.example", "capabilities": obj{"receiving": can}, "records": records})
	case path == "/domains/d1/verify":
		f.verifies++
		return answer(200, obj{})
	case path == "/emails/receiving":
		since, err := time.Parse(time.RFC3339, r.URL.Query().Get("start_date"))
		if err != nil {
			f.t.Error(err)
		}
		all := slices.DeleteFunc(slices.Clone(f.mail), func(m waiting) bool { return m.at.Before(since) })
		if after := r.URL.Query().Get("after"); after != "" {
			all = all[1+slices.IndexFunc(all, func(m waiting) bool { return m.id == after }):]
		}
		data := []obj{}
		for _, m := range all[:min(3, len(all))] {
			data = append(data, obj{"id": m.id, "to": m.to, "created_at": m.at.UTC().Format("2006-01-02T15:04:05.000Z")})
		}
		return answer(200, obj{"has_more": len(all) > 3, "data": data})
	}
	for _, m := range f.mail {
		if path == "/emails/receiving/"+m.id {
			return answer(200, obj{"id": m.id, "to": m.to, "cc": nil, "received_for": m.bcc, "authentication": m.auth, "raw": obj{"download_url": "https://files.example/" + m.id + "?Signature=" + url.QueryEscape("x/y")}})
		}
	}
	return answer(404, obj{"message": "not found"})
}

func (f *resendIn) add(m waiting) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mail = append([]waiting{m}, f.mail...)
}

// A computer at home gets its mail by asking Resend for it.
func TestPickup(t *testing.T) {
	var cfg config.Config
	e := start(t, func(c *config.Config) {
		c.ViaResend = true
		c.Relay = config.Relay{Host: "smtp.resend.com", User: "resend", Pass: "re_full", Port: 587}
		cfg = *c
	})
	ctx := context.Background()
	web := &resendIn{t: t, sendOnly: true}
	awake := func() *inbound.Pickup {
		return inbound.NewPickup(cfg, e.store, e.sending.Get, &http.Client{Transport: web}, e.dns, slog.New(slog.DiscardHandler))
	}
	p := awake()
	problem := func(want string) {
		t.Helper()
		got, err := ops.Receiving(ctx, e.store, cfg)
		must(t, err)
		if want == "" && got != "" || !strings.Contains(got, want) {
			t.Errorf("the problem is %q, want %q", got, want)
		}
	}
	b := e.signedIn()
	at := "/dashboard/domains/" + e.domain.ID

	p.Look(ctx)
	problem("can only send")
	has(t, b.get("/dashboard"), "Mail isn't coming in", "full access")
	web.sendOnly = false
	p = awake()
	p.Look(ctx)
	problem("")
	if strings.Contains(b.get("/dashboard"), "Mail isn't coming in") {
		t.Error("still says mail isn't coming in")
	}
	if !web.receiving || web.verifies != 1 {
		t.Errorf("receiving: %v, asked to verify %d times", web.receiving, web.verifies)
	}
	// Resend's records are shown and checked with the rest, and the MX record isn't this computer's name.
	page := b.get(at + "?check")
	has(t, page, "receive.forge.rmta.net", "p=KEY")
	if strings.Contains(page, "mail.a.example points to") || strings.Contains(page, "Add this domain to Resend") {
		t.Error("the page is for a server")
	}

	one, two := e.signUp("one"), e.signUp("two")
	now := time.Now()
	web.add(waiting{id: "old", at: now.Add(-3 * time.Hour), to: []string{"one@a.example"}, raw: e.mail("To: one@a.example\nSubject: Old\nMessage-ID: <old@x>", "x")})
	web.add(waiting{id: "m1", at: now, to: []string{"One <ONE@a.example>"}, raw: e.mail("To: one@a.example\nSubject: First\nMessage-ID: <1@x>", "hello")})
	web.add(waiting{id: "m2", at: now, to: []string{"list@y.example"}, bcc: []string{"two@a.example"}, raw: e.mail("To: list@y.example\nSubject: Hidden\nMessage-ID: <2@x>", "bcc")})
	web.add(waiting{id: "m3", at: now, to: []string{"nobody@a.example", "other@else.example"}, raw: e.mail("To: nobody@a.example\nSubject: No\nMessage-ID: <3@x>", "x")})
	p.Look(ctx)
	p.Look(ctx)
	got := func(key string) string {
		t.Helper()
		var out []string
		for _, m := range e.messages(key, "limit=100") {
			m := m.(obj)
			out = append(out, fmt.Sprint(m["subject"], " ", m["sender_verified"]))
		}
		slices.Sort(out)
		return strings.Join(out, ", ")
	}
	if g := got(one); g != "First true" {
		t.Errorf("one has %s", g)
	}
	if g := got(two); g != "Hidden true" {
		t.Errorf("two has %s", g)
	}
	if web.fetched != 3 {
		t.Errorf("fetched %d emails, want each once", web.fetched)
	}

	// Asleep: more than a page arrives. Then it wakes up without a network, and a new program finds it all, once.
	for i := range 8 {
		web.add(waiting{id: fmt.Sprint("s", i), at: now.Add(time.Duration(i+1) * time.Minute), to: []string{"one@a.example"}, raw: e.mail(fmt.Sprintf("To: one@a.example\nSubject: S%d\nMessage-ID: <s%d@x>", i, i), "x")})
	}
	web.offline = true
	p.Look(ctx)
	problem("couldn't reach Resend")
	web.offline = false
	p = awake()
	p.Look(ctx)
	p.Look(ctx)
	problem("")
	if g := got(one); g != "First true, S0 true, S1 true, S2 true, S3 true, S4 true, S5 true, S6 true, S7 true" {
		t.Errorf("after sleeping, one has %s", g)
	}

	// Who sent it: Resend's word counts for what only it could see, and a forged From isn't verified.
	plain := func(subject string) []byte {
		return []byte("From: ceo@x.example\r\nTo: two@a.example\r\nSubject: " + subject + "\r\nMessage-ID: <" + subject + "@x>\r\n\r\nx\r\n")
	}
	web.add(waiting{id: "f1", at: now, to: []string{"two@a.example"}, raw: plain("Forged"), auth: obj{"spf": "fail", "dkim": "gray", "dmarc": "fail"}})
	web.add(waiting{id: "f2", at: now, to: []string{"two@a.example"}, raw: plain("BySPF"), auth: obj{"spf": "pass", "dkim": "gray", "dmarc": "pass"}})
	p.Look(ctx)
	if g := got(two); g != "BySPF true, Forged false, Hidden true" {
		t.Errorf("two has %s", g)
	}
}
