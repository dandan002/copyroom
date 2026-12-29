// CopyRoom gives AI agents their own email addresses on a domain you control.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/dandan002/copyroom/internal/cli"
	"github.com/dandan002/copyroom/internal/config"
	"github.com/dandan002/copyroom/internal/relay"
	"github.com/dandan002/copyroom/internal/secret"
	"github.com/dandan002/copyroom/internal/store"
	"github.com/dandan002/copyroom/internal/ui"
)

func main() {
	config.AcceptOldNames()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	t := ui.Standard()
	if err := run(ctx, &t, os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Print(help(&t))
			return
		}
		if status, ok := errors.AsType[cli.Exit](err); ok {
			os.Exit(int(status))
		}
		if ctx.Err() != nil || errors.Is(err, ui.ErrStopped) {
			os.Exit(130)
		}
		t.Failed(err)
		os.Exit(1)
	}
}

func run(ctx context.Context, t *ui.Terminal, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		if len(args) == 2 && cli.Has(args[1]) {
			fmt.Print(cli.Help(args[1], t))
			return nil
		}
		if len(args) > 1 {
			if h := helpFor(strings.Join(args[1:], " "), t); h != "" {
				fmt.Print(h)
				return nil
			}
		}
		return flag.ErrHelp
	}
	cmd := args[0]
	if cli.Has(cmd) {
		return cli.Run(ctx, cli.Standard(), args)
	}
	args = args[1:]
	if cmd != "serve" && cmd != "dashboard" && cmd != "setup" && cmd != "check" {
		if len(args) == 0 {
			return fmt.Errorf("unknown command %q; see copyroom help", cmd)
		}
		cmd, args = cmd+" "+args[0], args[1:]
	}
	c, ok := commands[cmd]
	if cmd != "serve" && !ok {
		return fmt.Errorf("unknown command %q; see copyroom help", cmd)
	}

	cfg, err := config.FromEnv()
	if err != nil && cmd != "serve" && os.Getenv("COPYROOM_DATABASE_URL") == "" {
		return fmt.Errorf("%q only works on the server itself, where COPYROOM_DATABASE_URL is set", "copyroom "+cmd)
	}
	if err != nil {
		return err
	}
	if cmd == "check" {
		// It's for before there's a database too.
		a := &admin{Terminal: t, cfg: cfg}
		_, rest, err := parse(a, c, cmd, args)
		if err != nil {
			return err
		}
		if len(rest) != c.args {
			return wrongArguments(cmd, c.args, rest)
		}
		return c.run(a, ctx, rest)
	}
	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		return err
	}
	box, err := secret.LoadBox(cfg.SecretKey, cfg.DataDir)
	if err != nil {
		return err
	}
	sending, err := relay.New(ctx, cfg.Relay, cfg.Sandbox, st, box)
	if err != nil {
		return err
	}
	if cmd == "serve" {
		return serve(ctx, cfg, st, box, sending)
	}

	a := &admin{Terminal: t, cfg: cfg, sending: sending, store: st, box: box}
	org, rest, err := parse(a, c, cmd, args)
	if err != nil {
		return err
	}
	if a.org, err = st.Org(ctx, org); err != nil {
		return err
	}
	if ask := asks[cmd]; ask != nil && len(rest) == 0 && c.args == 1 && t.Asks() && !a.json {
		answer, err := ask(a, ctx)
		if err != nil {
			return err
		}
		rest = append(rest, answer)
	}
	if len(rest) != c.args {
		return wrongArguments(cmd, c.args, rest)
	}
	return c.run(a, ctx, rest)
}

// parse reads a command's flags, which may come before or after the rest.
func parse(a *admin, c command, cmd string, args []string) (org string, rest []string, err error) {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.Usage = func() {}
	fs.StringVar(&org, "org", "default", "")
	if c.flags != nil {
		c.flags(a, fs)
	}
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return "", nil, err
		}
		if args = fs.Args(); len(args) > 0 {
			rest, args = append(rest, args[0]), args[1:]
		}
	}
	return org, rest, nil
}
