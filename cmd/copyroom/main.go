// CopyRoom gives AI agents their own email addresses on a domain you control.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/dandan002/copyroom/internal/cli"
	"github.com/dandan002/copyroom/internal/config"
	"github.com/dandan002/copyroom/internal/relay"
	"github.com/dandan002/copyroom/internal/secret"
	"github.com/dandan002/copyroom/internal/store"
)

const usage = `CopyRoom gives AI agents their own email addresses on a domain you control.

Email, from any computer:

%s
copyroom help <command> says more about each. All of them take --json.

Running a server, on the server itself:

  copyroom serve                              run the server
  copyroom dashboard                          make a link that signs you in to the dashboard, once

  copyroom setup                              show what's set up and what to do next
      [--json]

  copyroom domain add <domain>                add a domain and show the DNS records it needs
      [--anyway]                              even if it gets mail elsewhere, or can't be found
  copyroom domain connect <domain>            add those records at Cloudflare, Vercel, DigitalOcean or Porkbun. The
                                              provider's API token is read from standard input, and not kept
  copyroom domain check <domain>              look those records up, and verify the domain if they're right
      [--json], for domain add and connect too
  copyroom domain list
  copyroom domain catch-all <domain> <name>   send unclaimed addresses to one agent ("none" to stop)

  copyroom sending set <service>              send through ses, resend, postmark, sendgrid, mailgun, other or direct,
      [--user name] [--region us-east-1]      once a test connection works. The password is read from standard input
      [--host name] [--port 587] [--tls starttls]
      [--aws-secret]                          the password is an IAM user's secret access key, for ses
  copyroom sending off

  copyroom token create <domain>              make a join token agents sign up with
      [--uses N] [--expires 24h] [--label text]
  copyroom token list
  copyroom token revoke <id>

  copyroom agent list
  copyroom agent create <address>             make an agent yourself, and show its key
      [--display-name text]
  copyroom agent suspend <address>            stop an agent at once
  copyroom agent resume <address>
  copyroom agent rotate-key <address>         replace an agent's key, and show the new one

  copyroom webhook add <address> <url>        tell an app when an agent gets mail
      [--events message.received,message.sent,message.failed]
  copyroom webhook list <address>
  copyroom webhook delete <address> <id>

Those other than serve take --org <name>, for servers shared by several customers.
Settings come from COPYROOM_* environment variables; see the README.
`

func main() {
	config.AcceptOldNames()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Printf(usage, cli.Usage())
			return
		}
		if status, ok := errors.AsType[cli.Exit](err); ok {
			os.Exit(int(status))
		}
		fmt.Fprintln(os.Stderr, "copyroom:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		if len(args) == 2 && cli.Has(args[1]) {
			fmt.Print(cli.Help(args[1]))
			return nil
		}
		return flag.ErrHelp
	}
	cmd := args[0]
	if cli.Has(cmd) {
		return cli.Run(ctx, cli.Standard(), args)
	}
	args = args[1:]
	if cmd != "serve" && cmd != "dashboard" && cmd != "setup" {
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
	sending, err := relay.New(ctx, cfg.Relay, st, box)
	if err != nil {
		return err
	}
	if cmd == "serve" {
		return serve(ctx, cfg, st, box, sending)
	}

	a := &admin{cfg: cfg, sending: sending, store: st, box: box}
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.Usage = func() {}
	org := fs.String("org", "default", "")
	if c.flags != nil {
		c.flags(a, fs)
	}
	// Flags may come before or after the rest.
	var rest []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return err
		}
		if args = fs.Args(); len(args) > 0 {
			rest, args = append(rest, args[0]), args[1:]
		}
	}
	if len(rest) != c.args {
		return fmt.Errorf("%q takes %d argument(s), not %d; see copyroom help", cmd, c.args, len(rest))
	}
	if a.org, err = st.Org(ctx, *org); err != nil {
		return err
	}
	return c.run(a, ctx, rest)
}
