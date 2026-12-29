package main

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"text/tabwriter"

	"golang.org/x/term"

	"github.com/dandan002/copyroom/internal/config"
	"github.com/dandan002/copyroom/internal/dns"
	"github.com/dandan002/copyroom/internal/ops"
	"github.com/dandan002/copyroom/internal/outbound"
	"github.com/dandan002/copyroom/internal/relay"
	"github.com/dandan002/copyroom/internal/store"
)

func (a *admin) setup(ctx context.Context, _ []string) error {
	s, err := ops.Progress(ctx, a.store, a.cfg, a.sending.Get(), &dns.Net{}, a.org)
	if err != nil {
		return err
	}
	if a.json {
		return printJSON(s)
	}
	fmt.Printf("%s\n\n", s.URL)
	next := ""
	err = table("STEP\tDONE\tNOW", func(w *tabwriter.Writer) {
		for _, step := range s.Steps {
			done := "no"
			if step.Done {
				done = "yes"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\n", step.Title, done, step.Now)
			next = cmp.Or(next, step.Do)
		}
	})
	if next != "" {
		fmt.Printf("\nNext: %s\n", next)
	}
	return err
}

func (a *admin) sendingSet(ctx context.Context, args []string) error {
	if a.sending.FromEnv() {
		return relay.ErrFromEnv
	}
	if args[0] != "direct" {
		var err error
		if a.options.Pass, err = readSecret("Password"); err != nil {
			return err
		}
	}
	r, err := relay.For(args[0], a.options)
	if err != nil {
		return err
	}
	sender := outbound.New(a.cfg.Hostname, outbound.Direct{Self: a.cfg.SMTPAddr}, a.sending.Get, a.store, slog.New(slog.DiscardHandler))
	if err := ops.SetSending(ctx, a.sending, sender, &dns.Net{}, a.cfg.Hostname, r); err != nil {
		return err
	}
	fmt.Printf("Mail now goes out through %s. The server starts using it within 15 seconds.\n", through(r))
	if !r.Direct {
		fmt.Println("If you haven't yet, add your domain there too, or it won't send for it.")
	}
	fmt.Println("The SPF record can differ from before. To see it: copyroom domain check <domain>")
	return nil
}

func (a *admin) sendingOff(ctx context.Context, _ []string) error {
	return a.sending.Save(ctx, config.Relay{})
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
func readSecret(what string) (string, error) {
	if in := int(os.Stdin.Fd()); term.IsTerminal(in) {
		fmt.Fprint(os.Stderr, what+" (it won't show): ")
		b, err := term.ReadPassword(in)
		fmt.Fprintln(os.Stderr)
		return strings.TrimSpace(string(b)), err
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
