package e2e

import (
	"context"
	"strings"
	"testing"

	"github.com/dandan002/copyroom/internal/config"
	"github.com/dandan002/copyroom/internal/ops"
	"github.com/dandan002/copyroom/internal/outbound"
	"github.com/dandan002/copyroom/internal/relay"
)

// What an agent setting a server up from the command line is told at each step.
func TestSetupProgress(t *testing.T) {
	e := start(t, func(c *config.Config) { c.Relay = config.Relay{} })
	ctx := context.Background()
	cfg := config.Config{Hostname: "mail.b.example", BaseURL: "https://mail.b.example"}
	org, err := e.store.Org(ctx, "new")
	must(t, err)
	is := func(want ...string) {
		t.Helper()
		s, err := ops.Progress(ctx, e.store, cfg, e.sending.Get(), e.dns, org)
		must(t, err)
		var todo []string
		for _, step := range s.Steps {
			if step.Done != (step.Do == "") {
				t.Errorf("%+v", step)
			}
			if !step.Done {
				todo = append(todo, step.ID+": "+step.Do)
			}
		}
		if s.Done != (len(want) == 0) || strings.Join(todo, "\n") != strings.Join(want, "\n") {
			t.Errorf("done: %v, to do:\n%s", s.Done, strings.Join(todo, "\n"))
		}
	}
	e.dns.set("a:mail.b.example", "203.0.113.9")
	domain, sending, agent := "domain: copyroom domain add <domain>", "sending: copyroom sending set direct", "agent: copyroom token create agents.b.example --uses 1 --expires 24h"
	// A new server sends by itself, until that's turned off.
	is(domain, "dns: copyroom domain connect <domain>", "agent: copyroom token create <domain> --uses 1 --expires 24h")
	must(t, e.sending.Save(ctx, config.Relay{}))
	is(domain, sending, "dns: copyroom domain connect <domain>", "agent: copyroom token create <domain> --uses 1 --expires 24h")

	d, err := ops.AddDomain(ctx, e.store, e.box, org, "agents.b.example")
	must(t, err)
	is(sending, "dns: copyroom domain connect agents.b.example", agent)

	// Settings that don't work aren't saved.
	sender := outbound.New(cfg.Hostname, outbound.Direct{DNS: e.dns}, e.sending.Get, e.store, nil)
	set := func(id string, o relay.Options) error {
		r, err := relay.For(id, o)
		must(t, err)
		return ops.SetSending(ctx, e.store, e.sending, sender, e.dns, cfg.Hostname, r)
	}
	if err := set("other", relay.Options{Host: "127.0.0.1", Port: 1, TLS: "none"}); err == nil || !strings.Contains(err.Error(), "Couldn't connect") {
		t.Errorf("got %v", err)
	}
	if err := set("direct", relay.Options{}); err == nil || !strings.Contains(err.Error(), "Reverse DNS: ") {
		t.Errorf("got %v", err)
	}
	if e.sending.Get().Enabled() {
		t.Error("saved settings that don't work")
	}
	must(t, set("other", relay.Options{Host: "127.0.0.1", Port: e.relayPort, TLS: "none"}))
	is("dns: copyroom domain connect agents.b.example", agent)

	must(t, e.store.MarkVerified(ctx, d.ID))
	is(agent)
	_, _, err = ops.CreateAgent(ctx, e.store, d, "bot", "")
	must(t, err)
	is()
}

func TestSetupGuide(t *testing.T) {
	e := start(t, nil)
	if got := e.ok("GET", "/setup.txt", "", nil)["raw"].(string); !strings.Contains(got, "sending set ses --region us-east-1") || strings.Contains(got, "{{") {
		t.Errorf("got %s", got)
	}
	has(t, e.signedIn().get("/docs"), "https://docs.copyroom.dev/setup.txt")
}
