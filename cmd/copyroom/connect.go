package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/dandan002/copyroom/internal/dns"
	"github.com/dandan002/copyroom/internal/ops"
	"github.com/dandan002/copyroom/internal/ui"
)

// domainConnect adds a domain's records at its DNS provider.
func (a *admin) domainConnect(ctx context.Context, args []string) error {
	d, err := a.domain(ctx, args[0])
	if err != nil {
		return err
	}
	names := &dns.Net{}
	done := a.Wait("Looking for its DNS provider")
	zone, servers := names.Zone(ctx, d.Name)
	done()
	host, ok := dns.HostOf(servers)
	if !ok {
		name, link := dns.Provider(servers)
		if name == "" {
			return fmt.Errorf("don't know who runs the DNS of %s, so add the records there yourself; to see them: copyroom domain check %s", d.Name, d.Name)
		}
		return fmt.Errorf("the DNS of %s is at %s, where you have to add the records yourself; to see them: copyroom domain check %s\n%s", zone, name, d.Name, link)
	}
	if a.Asks() {
		ink := a.ErrInk()
		fmt.Fprintf(a.Err, "\n  %s\n\n  Make a token here, to use once. %s\n  %s\n\n", ink.Bold(zone+" is at "+host.Name), host.Hint, ink.Blue(host.Link))
	}
	token, err := a.readSecret(ctx, host.Name+" "+host.Token)
	if err != nil {
		return err
	}
	secret := ""
	if host.Secret != "" {
		if secret, err = a.readSecret(ctx, host.Name+" "+host.Secret); err != nil {
			return err
		}
	}
	done = a.Wait("Adding records at " + host.Name)
	c, err := ops.Connect(ctx, dns.NewClient(), a.store, names, a.cfg.Hostname, a.sending.Get(), d, token, secret)
	done()
	if err != nil {
		return err
	}
	if a.json {
		if err := a.connectedJSON(d.Name, c); err != nil {
			return err
		}
	} else if a.PeopleOut {
		a.showConnected(d.Name, c)
	} else {
		for _, r := range c.Records {
			fmt.Printf("%-8s %s %s\n", map[string]string{"added": "added", "changed": "changed", "there": "found", "left": "skipped", "failed": "failed"}[r.Did], r.Type, r.Name)
			if r.Note != "" {
				fmt.Printf("         %s\n", r.Note)
			}
		}
		if c.Service != "" {
			fmt.Printf("\n%s knows about %s now, and is checking its records.\n", c.Service, d.Name)
		}
		if c.ServiceProblem != nil {
			fmt.Printf("\n%s. Add %s there yourself.\n", c.ServiceProblem, d.Name)
		}
		if !a.sending.Get().Enabled() {
			fmt.Printf("\nThe SPF record depends on how you send. Set that up with copyroom sending set <service>, then run this again.\n")
		}
	}
	if !c.OK() {
		return errors.New("some of it is left for you to do")
	}
	if !a.json && !a.PeopleOut {
		fmt.Printf("\nThe server verifies %s by itself, usually within a few minutes. To check now: copyroom domain check %s\n", d.Name, d.Name)
	}
	return nil
}

// showConnected says what happened to each record, with all of any that's left to do by hand.
func (a *admin) showConnected(domain string, c ops.Connected) {
	a.Space()
	var items []ui.Item
	var left []dns.Outcome
	for _, r := range c.Records {
		if !r.OK() {
			left = append(left, r)
			continue
		}
		did := map[string]string{"added": "added", "changed": "changed", "there": "already there"}[r.Did]
		if r.Note != "" {
			did += ". " + r.Note
		}
		items = append(items, ui.Item{Mark: ui.OK, Name: ui.Fit(r.Type, 5) + " " + r.Name, Text: did})
	}
	if c.Service != "" {
		items = append(items, ui.Item{Mark: ui.OK, Name: c.Service, Text: "knows about " + domain + ", and is checking its records"})
	}
	if len(items) > 0 {
		a.List(items)
		a.Space()
	}
	for _, r := range left {
		a.showRecord(ui.Bad, dns.Check{Record: r.Record})
		if r.Note != "" {
			a.Text("%s", r.Note)
			a.Space()
		}
	}
	if c.ServiceProblem != nil {
		a.Warn("%s. Add %s there yourself.", c.ServiceProblem, domain)
		a.Space()
	}
	if !a.sending.Get().Enabled() {
		a.Text("The SPF record depends on how you send. Set that up, then run this again:")
		a.Command("copyroom sending set")
		a.Space()
	}
	if c.OK() {
		a.Quiet("The server verifies %s by itself, usually within a few minutes. To check now:", domain)
		a.Command("copyroom domain check " + domain)
		a.Space()
	}
}

func (a *admin) connectedJSON(domain string, c ops.Connected) error {
	type record struct {
		Type   string `json:"type"`
		Name   string `json:"name"`
		Value  string `json:"value"`
		Result string `json:"result"`
		Note   string `json:"note,omitempty"`
	}
	records := []record{}
	for _, r := range c.Records {
		records = append(records, record{r.Type, r.Name, r.Value, r.Did, r.Note})
	}
	out := map[string]any{"domain": domain, "provider": c.Host.Name, "records": records, "ok": c.OK()}
	if c.Service != "" {
		out["service"] = c.Service
	}
	if c.ServiceProblem != nil {
		out["service_problem"] = c.ServiceProblem.Error()
	}
	return printJSON(out)
}
