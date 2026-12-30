package ops

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/dandan002/copyroom/internal/config"
	"github.com/dandan002/copyroom/internal/outbound"
	"github.com/dandan002/copyroom/internal/relay"
	"github.com/dandan002/copyroom/internal/store"
)

// Step is one of the things to do before agents can email, for whoever sets the server up from the command line.
type Step struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Done  bool   `json:"done"`
	// Unsure is whether it couldn't be checked from here, so that it's done as far as can be told. Now says how to be
	// sure.
	Unsure bool `json:"unsure,omitempty"`
	// Now is how it stands.
	Now string `json:"now"`
	// Do is what to do about it, if it isn't done.
	Do string `json:"do,omitempty"`
}

type Setup struct {
	URL   string `json:"url"`
	Done  bool   `json:"done"`
	Steps []Step `json:"steps"`
}

// Names looks up addresses.
type Names interface {
	LookupHost(ctx context.Context, name string) ([]string, error)
}

// Progress is how far a server's setup has come. The steps are in the order to do them.
func Progress(ctx context.Context, st *store.Store, cfg config.Config, sending config.Relay, dns Names, org string) (Setup, error) {
	s := Setup{URL: cfg.BaseURL}
	t, err := st.Totals(ctx, org)
	if err != nil {
		return s, err
	}
	domains, err := st.Domains(ctx, org)
	if err != nil {
		return s, err
	}

	name := Step{ID: "name", Title: "Public name"}
	if cfg.Sandbox {
		name.Done, name.Now = true, "not needed in the sandbox"
	} else if ips, err := dns.LookupHost(ctx, cfg.Hostname); err != nil || len(ips) == 0 {
		name.Now = cfg.Hostname + " doesn't point anywhere yet"
		name.Do = "Add an A record for " + cfg.Hostname + " with this server's public IP address."
	} else {
		name.Done, name.Now = true, cfg.Hostname+" points to "+strings.Join(ips, ", ")
	}

	domain := Step{ID: "domain", Title: "Domain", Done: len(domains) > 0, Now: "none added", Do: "copyroom domain add <domain>"}
	records := Step{ID: "dns", Title: "DNS records", Done: t.Verified > 0, Now: "waiting for a domain", Do: "copyroom domain connect <domain>"}
	invite := Step{ID: "agent", Title: "First agent", Done: t.Agents > 0, Now: "none yet", Do: "copyroom token create <domain> --uses 1 --expires 24h"}
	if len(domains) > 0 {
		var all, waiting []string
		use := ""
		for _, d := range domains {
			all = append(all, d.Name)
			if d.VerifiedAt == nil {
				waiting = append(waiting, d.Name)
			} else if use == "" {
				use = d.Name
			}
		}
		domain.Now = strings.Join(all, ", ")
		records.Now = "found"
		if len(waiting) > 0 {
			records.Now = "waiting for " + strings.Join(waiting, ", ")
			records.Do = "copyroom domain connect " + waiting[0]
		}
		if use == "" {
			use = all[0]
		}
		invite.Do = strings.Replace(invite.Do, "<domain>", use, 1)
	}
	if t.Agents > 0 {
		invite.Now = fmt.Sprintf("%d signed up", t.Agents)
	} else if t.Tokens > 0 {
		invite.Now = "invited, but not signed up yet"
	}

	send := Step{ID: "sending", Title: "Sending", Done: sending.Enabled(), Now: "turned off", Do: "copyroom sending set direct"}
	if send.Done {
		send.Now = relay.ServiceName(sending)
		if sending.Direct {
			send.Now = "by this server itself"
			last, err := LastDirect(ctx, st)
			if err != nil {
				return s, err
			}
			if p, ok := last.Problem(); ok {
				send.Done, send.Now, send.Do = false, "by this server itself, but "+strings.ToLower(p.Title)+" needs a change", "copyroom sending check"
			}
		}
	}

	s.Steps, s.Done = []Step{domain, name, send, records, invite}, true
	for i := range s.Steps {
		if s.Steps[i].Done {
			s.Steps[i].Do = ""
		} else {
			s.Done = false
		}
	}
	return s, nil
}

// SetSending has mail go out this way from now on, once it's shown to work.
func SetSending(ctx context.Context, st *store.Store, sending *relay.Source, sender *outbound.Sender, dns outbound.Names, hostname string, r config.Relay) error {
	if sending.FromEnv() {
		return relay.ErrFromEnv
	}
	if !r.Direct {
		if err := outbound.Check(ctx, hostname, r); err != nil {
			return fmt.Errorf("%s (%w)", outbound.Explain(err), err)
		}
		return sending.Save(ctx, r)
	}
	var problems []error
	steps := TryDirect(ctx, sender, dns)
	if err := SaveDirect(ctx, st, steps); err != nil {
		return err
	}
	for _, s := range steps {
		if !s.Done {
			problems = append(problems, errors.New(s.Title+": "+s.Do))
		}
	}
	if err := errors.Join(problems...); err != nil {
		return fmt.Errorf("this server can't send mail itself yet:\n%w", err)
	}
	return sending.Save(ctx, r)
}

// TryDirect is whether this server is ready to deliver mail itself, and what to do if it isn't.
func TryDirect(ctx context.Context, sender *outbound.Sender, dns outbound.Names) []Step {
	steps := make([]Step, len(outbound.DirectChecks))
	var wg sync.WaitGroup
	for i, c := range outbound.DirectChecks {
		wg.Go(func() {
			steps[i] = Step{ID: c.ID, Title: c.Title, Done: true, Now: "fine"}
			if p := sender.CheckDirect(ctx, dns, c.ID); p != nil {
				steps[i].Done, steps[i].Now, steps[i].Do = false, "needs a change", strings.TrimSpace(p.Text+" "+p.Detail)
			}
		})
	}
	wg.Wait()
	return steps
}
