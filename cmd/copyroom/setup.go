package main

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/dandan002/copyroom/internal/config"
	"github.com/dandan002/copyroom/internal/dns"
	"github.com/dandan002/copyroom/internal/ops"
	"github.com/dandan002/copyroom/internal/outbound"
	"github.com/dandan002/copyroom/internal/relay"
	"github.com/dandan002/copyroom/internal/store"
	"github.com/dandan002/copyroom/internal/ui"
)

func (a *admin) setup(ctx context.Context, _ []string) error {
	done := a.Wait("Checking")
	s, err := ops.Progress(ctx, a.store, a.cfg, a.sending.Get(), &dns.Net{}, a.org)
	done()
	if err != nil {
		return err
	}
	if a.json {
		return printJSON(s)
	}
	if a.PeopleOut {
		a.showSetup(s)
		return nil
	}
	fmt.Printf("%s\n\n", s.URL)
	next := ""
	var rows [][]string
	for _, step := range s.Steps {
		done := "no"
		if step.Done {
			done = "yes"
		}
		rows = append(rows, []string{step.Title, done, step.Now})
		next = cmp.Or(next, step.Do)
	}
	a.Table([]string{"STEP", "DONE", "NOW"}, rows)
	if next != "" {
		fmt.Printf("\nNext: %s\n", next)
	}
	return nil
}

// showSetup shows how far setting up has come, with the first thing that's left to do.
func (a *admin) showSetup(s ops.Setup) {
	a.Space()
	a.Heading("CopyRoom setup")
	a.Quiet("%s", s.URL)
	a.Space()
	var items []ui.Item
	var next *ops.Step
	for i, step := range s.Steps {
		item := ui.Item{Mark: ui.Todo, Name: step.Title, Text: step.Now}
		if step.Done {
			item.Mark = ui.OK
		} else if next == nil {
			next, item.Mark = &s.Steps[i], ui.Next
		}
		items = append(items, item)
	}
	a.List(items)
	a.Space()
	if next == nil {
		a.Done("Everything's set up")
	} else if strings.HasPrefix(next.Do, "copyroom ") {
		a.Quiet("Next:")
		a.Command(next.Do)
	} else {
		a.Text("%s", next.Do)
	}
	a.Space()
}

func (a *admin) sendingSet(ctx context.Context, args []string) error {
	if a.sending.FromEnv() {
		return relay.ErrFromEnv
	}
	if args[0] != "direct" {
		if a.Asks() {
			if err := a.askOptions(ctx, args[0]); err != nil {
				return err
			}
		}
		// What's wrong with the rest is worth knowing before finding the password.
		try := a.options
		try.Pass = "x"
		if _, err := relay.For(args[0], try); err != nil {
			return err
		}
		var err error
		if a.options.Pass, err = a.readSecret(ctx, passwordName(args[0], a.options.AWSSecret)); err != nil {
			return err
		}
	}
	r, err := relay.For(args[0], a.options)
	if err != nil {
		return err
	}
	done := a.Wait("Testing the connection to " + through(r))
	err = ops.SetSending(ctx, a.store, a.sending, a.sender(), &dns.Net{}, a.cfg.Hostname, r)
	done()
	if err != nil {
		return err
	}
	if a.PeopleOut {
		a.Done("Mail now goes out through %s", through(r))
		a.Space()
		a.Quiet("The server starts using it within 15 seconds.")
		if !r.Direct {
			a.Text("If you haven't yet, add your domain there too, or it won't send for it.")
		}
		a.Space()
		a.Quiet("The SPF record can differ from before. To see it:")
		a.Command("copyroom domain check <domain>")
		a.Space()
		return nil
	}
	fmt.Printf("Mail now goes out through %s. The server starts using it within 15 seconds.\n", through(r))
	if !r.Direct {
		fmt.Println("If you haven't yet, add your domain there too, or it won't send for it.")
	}
	fmt.Println("The SPF record can differ from before. To see it: copyroom domain check <domain>")
	return nil
}

// sendingCheck is whether mail can go out the way it's set up to.
func (a *admin) sendingCheck(ctx context.Context, _ []string) error {
	r := a.sending.Get()
	if !r.Enabled() {
		return errors.New("sending is off. To have this server send: copyroom sending set direct")
	}
	stop := a.Wait("Checking")
	var steps []ops.Step
	if r.Direct {
		steps = ops.TryDirect(ctx, a.sender(), &dns.Net{})
		if err := ops.SaveDirect(ctx, a.store, steps); err != nil {
			stop()
			return err
		}
	} else {
		s := ops.Step{ID: "service", Title: through(r), Done: true, Now: "connects"}
		if err := outbound.Check(ctx, a.cfg.Hostname, r); err != nil {
			s.Done, s.Now, s.Do = false, "doesn't connect", outbound.Explain(err)+" "+err.Error()
		}
		steps = []ops.Step{s}
	}
	stop()
	return a.checked(steps, "some mail won't go out, or will be refused, until that's fixed")
}

func (a *admin) sender() *outbound.Sender {
	return outbound.New(a.cfg.Hostname, outbound.Direct{Self: a.cfg.SMTPAddr}, a.sending.Get, a.store, slog.New(slog.DiscardHandler))
}

func (a *admin) sendingOff(ctx context.Context, _ []string) error {
	return a.did(a.sending.Save(ctx, config.Relay{}), "Sending is off. Agents can still get mail")
}

func through(r config.Relay) string {
	if r.Direct {
		return "this server itself"
	}
	return relay.ServiceName(r)
}

var stdin = bufio.NewReader(io.LimitReader(os.Stdin, 64<<10))

// readSecret takes a password from standard input, never from an argument, where other programs and the shell's history
// would see it.
func (a *admin) readSecret(ctx context.Context, name string) (string, error) {
	if a.Asks() {
		return a.Secret(ctx, name, "")
	}
	line, err := stdin.ReadString('\n')
	if err != nil && err != io.EOF {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

// domainJSON is a domain and its records for a program. Without checks, nobody has looked for the records yet.
func (a *admin) domainJSON(d store.Domain, checks []dns.Check, verified bool) error {
	type record struct {
		Type     string `json:"type"`
		Name     string `json:"name"`
		Value    string `json:"value"`
		Required bool   `json:"required"`
		Why      string `json:"why"`
		OK       *bool  `json:"ok,omitempty"`
		Found    string `json:"found,omitempty"`
	}
	var records []record
	for i, r := range dns.Records(d, a.cfg.Hostname, a.sending.Get()) {
		out := record{Type: r.Type, Name: r.Name, Value: r.Value, Required: r.Required, Why: r.Why}
		if checks != nil {
			out.OK, out.Found = &checks[i].OK, checks[i].Found
		}
		records = append(records, out)
	}
	return printJSON(map[string]any{"domain": d.Name, "verified": verified, "records": records})
}

func printJSON(v any) error {
	e := json.NewEncoder(os.Stdout)
	e.SetEscapeHTML(false)
	return e.Encode(v)
}
