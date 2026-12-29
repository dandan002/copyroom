package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/dandan002/copyroom/internal/api"
	"github.com/dandan002/copyroom/internal/config"
	"github.com/dandan002/copyroom/internal/dns"
	"github.com/dandan002/copyroom/internal/ops"
	"github.com/dandan002/copyroom/internal/relay"
	"github.com/dandan002/copyroom/internal/secret"
	"github.com/dandan002/copyroom/internal/store"
	"github.com/dandan002/copyroom/internal/ui"
)

type admin struct {
	*ui.Terminal
	cfg     config.Config
	sending *relay.Source
	store   *store.Store
	box     *secret.Box
	org     string

	uses                int
	expires             time.Duration
	label, displayName  string
	events              string
	verifyWithoutChecks bool
	json                bool
	anyway              bool
	options             relay.Options
}

type command struct {
	args  int
	flags func(*admin, *flag.FlagSet)
	run   func(*admin, context.Context, []string) error
}

func jsonFlag(a *admin, f *flag.FlagSet) { f.BoolVar(&a.json, "json", false, "") }

var commands = map[string]command{
	"setup": {0, jsonFlag, (*admin).setup},
	"sending set": {1, func(a *admin, f *flag.FlagSet) {
		f.StringVar(&a.options.Region, "region", "", "")
		f.StringVar(&a.options.Host, "host", "", "")
		f.IntVar(&a.options.Port, "port", 0, "")
		f.StringVar(&a.options.User, "user", "", "")
		f.StringVar(&a.options.TLS, "tls", "", "")
		f.BoolVar(&a.options.AWSSecret, "aws-secret", false, "")
	}, (*admin).sendingSet},
	"sending off": {0, nil, (*admin).sendingOff},
	"dashboard":   {0, nil, (*admin).dashboard},
	"domain add": {1, func(a *admin, f *flag.FlagSet) {
		jsonFlag(a, f)
		f.BoolVar(&a.anyway, "anyway", false, "")
	}, (*admin).domainAdd},
	"domain connect":   {1, jsonFlag, (*admin).domainConnect},
	"domain list":      {0, nil, (*admin).domainList},
	"domain catch-all": {2, nil, (*admin).domainCatchAll},
	"domain check": {1, func(a *admin, f *flag.FlagSet) {
		jsonFlag(a, f)
		// For trying things out on a domain that isn't real.
		f.BoolVar(&a.verifyWithoutChecks, "skip-dns", false, "")
	}, (*admin).domainCheck},
	"token create": {1, func(a *admin, f *flag.FlagSet) {
		f.IntVar(&a.uses, "uses", 0, "")
		f.DurationVar(&a.expires, "expires", 0, "")
		f.StringVar(&a.label, "label", "", "")
	}, (*admin).tokenCreate},
	"token list":       {0, nil, (*admin).tokenList},
	"token revoke":     {1, nil, (*admin).tokenRevoke},
	"agent list":       {0, nil, (*admin).agentList},
	"agent create":     {1, func(a *admin, f *flag.FlagSet) { f.StringVar(&a.displayName, "display-name", "", "") }, (*admin).agentCreate},
	"agent suspend":    {1, nil, (*admin).agentSuspend},
	"agent resume":     {1, nil, (*admin).agentResume},
	"agent rotate-key": {1, nil, (*admin).agentRotateKey},
	"webhook add":      {2, func(a *admin, f *flag.FlagSet) { f.StringVar(&a.events, "events", store.MessageReceived, "") }, (*admin).webhookAdd},
	"webhook list":     {1, nil, (*admin).webhookList},
	"webhook delete":   {2, nil, (*admin).webhookDelete},
}

func (a *admin) dashboard(ctx context.Context, _ []string) error {
	link, err := ops.LoginLink(ctx, a.store, a.cfg.BaseURL)
	if err != nil {
		return err
	}
	if !a.PeopleOut {
		fmt.Printf("%s\n\nOpen it within the hour to sign in. It works once.\n", link)
		return nil
	}
	a.Space()
	a.Heading("Sign in to the dashboard")
	a.Copy(link)
	a.Space()
	a.Quiet("Open it within the hour. It works once.")
	a.Space()
	return nil
}

func (a *admin) domainAdd(ctx context.Context, args []string) error {
	if !a.anyway {
		done := a.Wait("Looking it up")
		doubt, ok := errors.AsType[ops.Doubt](ops.Consider(ctx, &dns.Net{}, a.cfg.Hostname, args[0]))
		done()
		if ok && a.Asks() && !a.json {
			name, err := a.settle(ctx, args[0], doubt)
			if err != nil {
				return err
			}
			args = []string{name}
		} else if ok {
			if doubt.Instead != "" {
				return fmt.Errorf("%s\nTry: copyroom domain add %s\nOr use it all the same, with --anyway", doubt.Text, doubt.Instead)
			}
			return fmt.Errorf("%s\nTo add it all the same, use --anyway", doubt.Text)
		}
	}
	d, err := ops.AddDomain(ctx, a.store, a.box, a.org, args[0])
	if err != nil {
		return err
	}
	if a.json {
		return a.domainJSON(d, nil, false)
	}
	if a.PeopleOut {
		a.showAdded(ctx, d)
		return nil
	}
	fmt.Printf("Added %s. Create these DNS records:\n\n", d.Name)
	for _, r := range dns.Records(d, a.cfg.Hostname, a.sending.Get()) {
		printRecord(r)
	}
	if a.cfg.Hostname == "localhost" {
		fmt.Print("COPYROOM_HOSTNAME isn't set, so there's no MX record: agents can send, but not get mail from the internet.\n\n")
	}
	if a.sending.Get().IsSES() {
		fmt.Printf("Also verify %s as an identity in Amazon SES, or SES won't send for it.\n\n", d.Name)
	}
	if _, servers := (&dns.Net{}).Zone(ctx, d.Name); len(servers) > 0 {
		if h, ok := dns.HostOf(servers); ok {
			fmt.Printf("Its DNS is at %s, where CopyRoom can add them for you: copyroom domain connect %s\n\n", h.Name, d.Name)
		} else if name, link := dns.Provider(servers); name != "" {
			fmt.Printf("Its DNS is at %s. %s\n\n", name, link)
		}
	}
	fmt.Printf("The server looks for them every couple of minutes. To check now: copyroom domain check %s\n", d.Name)
	return nil
}

// settle asks what to do about a domain that may be the wrong one to use.
func (a *admin) settle(ctx context.Context, name string, doubt ops.Doubt) (string, error) {
	a.Warn("%s", doubt.Text)
	var names []string
	var cs []ui.Choice
	if doubt.Instead != "" {
		names, cs = append(names, doubt.Instead), append(cs, ui.Choice{Name: "Use " + doubt.Instead})
	}
	names = append(names, "", name)
	cs = append(cs, ui.Choice{Name: "Stop here"}, ui.Choice{Name: "Use " + name + " anyway"})
	i, err := a.Choose(ctx, "What now?", cs)
	if err == nil && names[i] == "" {
		err = ui.ErrStopped
	}
	return names[i], err
}

func (a *admin) showAdded(ctx context.Context, d store.Domain) {
	done := a.Wait("Looking for its DNS provider")
	_, servers := (&dns.Net{}).Zone(ctx, d.Name)
	done()
	a.Space()
	a.Done("Added %s", d.Name)
	a.Space()
	create := "Create these DNS records:"
	if h, ok := dns.HostOf(servers); ok {
		a.Text("Its DNS is at %s, where CopyRoom can add the records for you:", h.Name)
		a.Command("copyroom domain connect " + d.Name)
		create = "Or create them yourself:"
	} else if name, link := dns.Provider(servers); name != "" {
		create = "Its DNS is at " + name + ". Create these records there:"
		if link != "" {
			a.Quiet("%s", link)
		}
	}
	if a.cfg.Hostname == "localhost" {
		a.Space()
		a.Quiet("COPYROOM_HOSTNAME isn't set, so there's no MX record: agents can send, but not get mail from the internet.")
	}
	a.Space()
	a.Text("%s", create)
	a.Space()
	for _, r := range dns.Records(d, a.cfg.Hostname, a.sending.Get()) {
		a.showRecord(ui.Todo, dns.Check{Record: r})
	}
	if a.sending.Get().IsSES() {
		a.Warn("Also verify %s as an identity in Amazon SES, or SES won't send for it.", d.Name)
		a.Space()
	}
	a.Quiet("The server looks for them every couple of minutes. To check now:")
	a.Command("copyroom domain check " + d.Name)
	a.Space()
}

// showRecord shows a record for people, each part whole and on a line of its own to copy from.
func (a *admin) showRecord(m ui.Mark, c dns.Check) {
	why := strings.ToUpper(c.Why[:1]) + c.Why[1:]
	if !c.Required {
		why += ". Recommended"
	}
	a.List([]ui.Item{{Mark: m, Name: ui.Fit(c.Type, 3), Text: why}})
	a.Field("Name", 5, c.Name)
	a.Field("Value", 5, a.Ink().Blue(c.Value))
	if c.Found != "" {
		a.Field("Now", 5, a.Ink().Red(c.Found))
	}
	a.Space()
}

// showChecks says what was found in a line each, and all there is to know about the rest.
func (a *admin) showChecks(d store.Domain, checks []dns.Check) {
	a.Space()
	a.Heading("DNS records for " + d.Name)
	a.Space()
	var found []ui.Item
	for _, c := range checks {
		if c.OK {
			found = append(found, ui.Item{Mark: ui.OK, Name: c.Type, Text: c.Name})
		}
	}
	if len(found) > 0 {
		a.List(found)
		a.Space()
	}
	for _, c := range checks {
		if !c.OK {
			mark := ui.Bad
			if !c.Required && c.Found == "" {
				mark = ui.Todo
			}
			a.showRecord(mark, c)
		}
	}
}

func printRecord(r dns.Record) {
	need := "recommended"
	if r.Required {
		need = "required"
	}
	fmt.Printf("  %s  %s\n  %s\n  (%s: %s)\n\n", r.Type, r.Name, r.Value, need, r.Why)
}

func (a *admin) domainCheck(ctx context.Context, args []string) error {
	d, err := a.domain(ctx, args[0])
	if err != nil {
		return err
	}
	if a.verifyWithoutChecks {
		if err := a.store.MarkVerified(ctx, d.ID); err != nil {
			return err
		}
		a.Done("Verified without looking at DNS. Mail to and from the real internet won't work until the records exist.")
		return nil
	}
	done := a.Wait("Looking up DNS records")
	checks, ok := dns.CheckAll(ctx, &dns.Net{}, d, a.cfg.Hostname, a.sending.Get())
	done()
	if a.json {
		if err := a.domainJSON(d, checks, ok); err != nil {
			return err
		}
	} else if a.PeopleOut {
		a.showChecks(d, checks)
	} else {
		printChecks(checks)
	}
	if !ok {
		if d.VerifiedAt != nil {
			return errors.New("the domain was verified before, but required records are gone now")
		}
		return errors.New("not verified yet; DNS changes can take a while to show up")
	}
	if err := a.store.MarkVerified(ctx, d.ID); err != nil {
		return err
	}
	if a.json {
		return nil
	}
	if a.PeopleOut {
		a.Done("%s is verified", d.Name)
		a.Space()
		a.Quiet("To let agents sign up:")
		a.Command("copyroom token create " + d.Name)
		a.Space()
		return nil
	}
	fmt.Printf("%s is verified. To let agents sign up: copyroom token create %s\n", d.Name, d.Name)
	return nil
}

func printChecks(checks []dns.Check) {
	for _, c := range checks {
		if c.OK {
			fmt.Printf("found    %s %s\n", c.Type, c.Name)
		}
	}
	missing := false
	for _, c := range checks {
		if !c.OK {
			if !missing {
				fmt.Print("\nMissing or different:\n\n")
			}
			missing = true
			printRecord(c.Record)
			if c.Found != "" {
				fmt.Printf("  found now: %s\n\n", c.Found)
			}
		}
	}
}

func (a *admin) domainList(ctx context.Context, _ []string) error {
	ds, err := a.store.Domains(ctx, a.org)
	if err != nil {
		return err
	}
	var rows [][]string
	for _, d := range ds {
		rows = append(rows, []string{d.Name, when(d.VerifiedAt, "not yet")})
	}
	a.list([]string{"DOMAIN", "VERIFIED"}, rows, "No domains yet. To add one:", "copyroom domain add")
	return nil
}

func (a *admin) domainCatchAll(ctx context.Context, args []string) error {
	d, err := a.domain(ctx, args[0])
	if err != nil {
		return err
	}
	name := args[1]
	if name == "none" {
		name = ""
	}
	err = a.store.SetCatchAll(ctx, d.ID, name)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("there's no agent called %s on %s", name, d.Name)
	}
	if name == "" {
		return a.did(err, "Unclaimed addresses on %s are turned away", d.Name)
	}
	return a.did(err, "Unclaimed addresses on %s go to %s", d.Name, name)
}

func (a *admin) tokenCreate(ctx context.Context, args []string) error {
	d, err := a.domain(ctx, args[0])
	if err != nil {
		return err
	}
	token, err := ops.NewJoinToken(ctx, a.store, d, a.label, a.uses, a.expires)
	if err != nil {
		return err
	}
	if a.PeopleOut {
		a.Space()
		a.Done("Made a join token for %s", d.Name)
		a.Space()
		a.Copy(token)
		a.Space()
		a.Quiet("It's shown only now. To give it to an agent, say:")
		a.print("  Read %s/llms.txt and sign up for an email address with join token %s", a.cfg.BaseURL, token)
		a.Space()
		if d.VerifiedAt == nil {
			a.Warn("It starts working once %s is verified.", d.Name)
			a.Space()
		}
		return nil
	}
	fmt.Printf("%s\n\nIt's shown only now. Give it to your agents with:\n\n  Read %s/llms.txt and sign up for an email address with join token %s\n", token, a.cfg.BaseURL, token)
	if d.VerifiedAt == nil {
		fmt.Printf("\nIt starts working once %s is verified.\n", d.Name)
	}
	return nil
}

func (a *admin) tokenList(ctx context.Context, _ []string) error {
	ts, err := a.store.JoinTokens(ctx, a.org)
	if err != nil {
		return err
	}
	var rows [][]string
	for _, t := range ts {
		used := fmt.Sprint(t.Uses)
		if t.MaxUses != nil {
			used = fmt.Sprintf("%d of %d", t.Uses, *t.MaxUses)
		}
		rows = append(rows, []string{t.ID, t.Domain, t.Label, used, when(t.ExpiresAt, "never"), when(t.RevokedAt, "-")})
	}
	a.list([]string{"ID", "DOMAIN", "LABEL", "USED", "EXPIRES", "REVOKED"}, rows, "No join tokens yet. To make one:", "copyroom token create")
	return nil
}

func (a *admin) tokenRevoke(ctx context.Context, args []string) error {
	return a.did(a.store.RevokeJoinToken(ctx, a.org, args[0]), "Revoked %s", args[0])
}

func (a *admin) agentList(ctx context.Context, _ []string) error {
	as, err := a.store.Agents(ctx, a.org)
	if err != nil {
		return err
	}
	var rows [][]string
	for _, ag := range as {
		// Agents write their own descriptions.
		desc := fmt.Sprintf("%q", strings.Join(strings.Fields(strings.ToValidUTF8(ag.Description, "")), " "))
		if a.PeopleOut && desc == `""` {
			desc = ""
		}
		rows = append(rows, []string{ag.Address, when(&ag.CreatedAt, ""), when(ag.SuspendedAt, "-"), desc})
	}
	a.list([]string{"ADDRESS", "SIGNED UP", "SUSPENDED", "DESCRIPTION"}, rows, "No agents yet. To invite one:", "copyroom token create")
	return nil
}

func (a *admin) agentCreate(ctx context.Context, args []string) error {
	name, domain, _ := strings.Cut(strings.ToLower(args[0]), "@")
	d, err := a.domain(ctx, domain)
	if err != nil {
		return err
	}
	ag, key, err := ops.CreateAgent(ctx, a.store, d, name, a.displayName)
	if err != nil {
		return err
	}
	if a.PeopleOut {
		a.showSecret("Made "+ag.Address, "Key", key, "The key is shown only now.")
		return nil
	}
	fmt.Printf("%s\n%s\n\nThe key is shown only now.\n", ag.Address, key)
	return nil
}

func (a *admin) agentSuspend(ctx context.Context, args []string) error {
	return a.did(a.withAgent(ctx, args[0], a.store.Suspend), "Stopped %s. Its key doesn't work, and it gets no mail", args[0])
}

func (a *admin) agentResume(ctx context.Context, args []string) error {
	return a.did(a.withAgent(ctx, args[0], a.store.Resume), "%s is working again", args[0])
}

func (a *admin) agentRotateKey(ctx context.Context, args []string) error {
	return a.withAgent(ctx, args[0], func(ctx context.Context, id string) error {
		key, err := ops.NewKey(ctx, a.store, id)
		if err != nil {
			return err
		}
		if a.PeopleOut {
			a.showSecret("Replaced the key of "+args[0], "Key", key, "The key is shown only now, and the old one has stopped working.")
		} else {
			fmt.Printf("%s\n\nThe key is shown only now, and the old one has stopped working.\n", key)
		}
		hooks, err := a.store.Webhooks(ctx, id)
		if err != nil {
			return fmt.Errorf("the key was replaced, but its webhooks can't be listed: %w", err)
		}
		if len(hooks) > 0 && a.PeopleOut {
			a.Warn("These webhooks still work. Remove any you don't recognise.")
			a.Space()
			var rows [][]string
			for _, h := range hooks {
				rows = append(rows, []string{h.ID, fmt.Sprintf("%q", h.URL)})
			}
			a.Table([]string{"ID", "URL"}, rows)
			a.Space()
			a.Command("copyroom webhook delete " + args[0] + " <id>")
			a.Space()
		} else if len(hooks) > 0 {
			fmt.Printf("\nThese webhooks still work. Remove any you don't recognise with copyroom webhook delete %s <id>:\n\n", args[0])
			for _, h := range hooks {
				fmt.Printf("%s  %s\n", h.ID, h.URL)
			}
		}
		return nil
	})
}

func (a *admin) webhookAdd(ctx context.Context, args []string) error {
	ag, err := a.agent(ctx, args[0])
	if err != nil {
		return err
	}
	w, key, err := api.AddWebhook(ctx, a.cfg, a.store, a.box, ag, args[1], strings.Split(a.events, ","))
	if err != nil {
		return err
	}
	if a.PeopleOut {
		a.showSecret("Added webhook "+w.ID, "Secret", key, "Requests are signed with the secret. It's shown only now.")
		return nil
	}
	fmt.Printf("%s\n%s\n\nThe first is its id, the second the secret its requests are signed with, shown only now.\n", w.ID, key)
	return nil
}

func (a *admin) webhookList(ctx context.Context, args []string) error {
	ag, err := a.agent(ctx, args[0])
	if err != nil {
		return err
	}
	ws, err := a.store.Webhooks(ctx, ag.ID)
	if err != nil {
		return err
	}
	var rows [][]string
	for _, w := range ws {
		rows = append(rows, []string{w.ID, fmt.Sprintf("%q", w.URL), strings.Join(w.Events, ",")})
	}
	a.list([]string{"ID", "URL", "EVENTS"}, rows, "No webhooks yet. To add one:", "copyroom webhook add "+args[0]+" <url>")
	return nil
}

func (a *admin) webhookDelete(ctx context.Context, args []string) error {
	ag, err := a.agent(ctx, args[0])
	if err != nil {
		return err
	}
	return a.did(a.store.DeleteWebhook(ctx, ag.ID, args[1]), "Deleted webhook %s", args[1])
}

func (a *admin) agent(ctx context.Context, address string) (store.Agent, error) {
	ag, err := a.store.AgentByAddress(ctx, a.org, address)
	if errors.Is(err, store.ErrNotFound) {
		return ag, fmt.Errorf("there's no agent at %s", address)
	}
	return ag, err
}

func (a *admin) withAgent(ctx context.Context, address string, fn func(context.Context, string) error) error {
	ag, err := a.agent(ctx, address)
	if err != nil {
		return err
	}
	return fn(ctx, ag.ID)
}

func (a *admin) domain(ctx context.Context, name string) (store.Domain, error) {
	d, err := a.store.Domain(ctx, a.org, name)
	if errors.Is(err, store.ErrNotFound) {
		return d, fmt.Errorf("%s hasn't been added; run: copyroom domain add %s", name, name)
	}
	return d, err
}

// did says that something worked, to people. Programs go by the exit status.
func (a *admin) did(err error, format string, args ...any) error {
	if err == nil && a.PeopleOut {
		a.Done(format, args...)
	}
	return err
}

// list shows a table, or to people, what to do when there's nothing in it.
func (a *admin) list(heads []string, rows [][]string, none, command string) {
	if !a.PeopleOut {
		a.Table(heads, rows)
		return
	}
	a.Space()
	if len(rows) == 0 {
		a.Quiet("%s", none)
		a.Command(command)
	} else {
		a.Table(heads, rows)
	}
	a.Space()
}

// showSecret shows something that can't be shown again.
func (a *admin) showSecret(done, name, value, note string) {
	a.Space()
	a.Done("%s", done)
	a.Space()
	a.Field(name, ui.Columns(name), a.Ink().Blue(value))
	a.Space()
	a.Quiet("%s", note)
	a.Space()
}

func (a *admin) print(format string, args ...any) { fmt.Fprintf(a.Out, format+"\n", args...) }

func when(t *time.Time, none string) string {
	if t == nil {
		return none
	}
	return t.Local().Format("2006-01-02 15:04")
}
