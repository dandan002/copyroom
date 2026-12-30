package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/dandan002/copyroom/internal/dns"
	"github.com/dandan002/copyroom/internal/ops"
	"github.com/dandan002/copyroom/internal/ui"
)

// check is whether the internet can reach this server. With --wait it keeps looking, since DNS and certificates take a
// while.
func (a *admin) check(ctx context.Context, _ []string) error {
	if a.cfg.Sandbox {
		return errors.New("the sandbox can't be reached from the internet, so there's nothing to check")
	}
	reach := ops.Reach{
		Web:   &http.Client{Timeout: 20 * time.Second},
		Names: &dns.Net{},
		Dial:  (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
		Local: localWeb(a.cfg.Proxy),
	}
	look := func() []ops.Step {
		if a.nameOnly {
			return []ops.Step{reach.Name(ctx, a.cfg)}
		}
		return reach.All(ctx, a.cfg)
	}
	left := func(s ops.Step) bool { return !s.Done }

	began := time.Now()
	stop := a.Wait("Checking " + a.cfg.Hostname)
	steps := look()
	// What only takes a moment isn't worth telling anyone to fix.
	for !a.nameOnly && slices.ContainsFunc(steps, left) && ctx.Err() == nil && time.Since(began) < min(a.wait, 30*time.Second) {
		pause(ctx, 3*time.Second)
		steps = look()
	}
	stop()
	// A program only wants to know how it ended.
	waits := slices.ContainsFunc(steps, left) && time.Since(began) < a.wait
	if a.PeopleOut && !a.json && waits {
		a.showReach(steps)
	}
	if waits {
		stop = a.Wait("Waiting for that. Ctrl-C to stop")
		for slices.ContainsFunc(steps, left) && ctx.Err() == nil && time.Since(began) < a.wait {
			pause(ctx, 5*time.Second)
			steps = look()
		}
		stop()
	}
	if ctx.Err() != nil {
		return ui.ErrStopped
	}
	return a.checked(steps, "the internet can't reach this server yet")
}

// checked shows how some checks went, and fails with a problem if any did.
func (a *admin) checked(steps []ops.Step, problem string) error {
	left := func(s ops.Step) bool { return !s.Done }
	if !a.json {
		a.showReach(steps)
	}
	ok := !slices.ContainsFunc(steps, left)
	if a.json {
		if err := printJSON(map[string]any{"ok": ok, "checks": steps}); err != nil {
			return err
		}
	}
	if !ok {
		return errors.New(problem)
	}
	return nil
}

// localWeb is where to find the web server in front of CopyRoom, when the proxy it's told about is one name or address,
// as the one that comes with it is.
func localWeb(proxy string) string {
	proxy = strings.TrimSpace(proxy)
	if proxy == "" || strings.ContainsAny(proxy, ",/") {
		return ""
	}
	return net.JoinHostPort(proxy, "443")
}

func pause(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func (a *admin) showReach(steps []ops.Step) {
	if !a.PeopleOut {
		for _, s := range steps {
			state := "ok"
			if !s.Done {
				state = "no"
			} else if s.Unsure {
				state = "?"
			}
			fmt.Printf("%-3s %s: %s\n", state, s.Title, s.Now)
			if s.Do != "" {
				fmt.Printf("    %s\n", s.Do)
			}
		}
		return
	}
	var items []ui.Item
	for _, s := range steps {
		m := ui.OK
		if !s.Done {
			m = ui.Bad
		} else if s.Unsure {
			m = ui.Unsure
		}
		items = append(items, ui.Item{Mark: m, Name: s.Title, Text: s.Now})
	}
	a.Space()
	a.List(items)
	a.Space()
	for _, s := range steps {
		if s.Do != "" {
			a.Text("%s", s.Do)
			a.Space()
		}
	}
}
