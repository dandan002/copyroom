package main

import (
	"fmt"
	"strings"

	"github.com/dandan002/copyroom/internal/cli"
	"github.com/dandan002/copyroom/internal/ui"
)

// use is what a command takes and does.
type use struct {
	usage, about string
	flags        [][2]string // one without a name says more about the command
}

var serverHelp = []struct {
	title string
	uses  []use
}{
	{"On the server", []use{
		{"setup", "show what's set up and what to do next", [][2]string{{"--json", "for a program"}}},
		{"check", "see whether the internet can reach this server: its name, https and mail", [][2]string{
			{"--name", "only whether its name points here"},
			{"--wait <time>", "keep looking until it can, or for this long, such as 10m"},
			{"--json", "for a program"},
		}},
		{"dashboard", "make a link that signs you in to the dashboard, once", nil},
		{"serve", "run the server", nil},
	}},
	{"Domains", []use{
		{"domain add <domain>", "add a domain and show the DNS records it needs", [][2]string{{"--anyway", "even if it gets mail elsewhere, or can't be found"}, {"--json", "for a program"}}},
		{"domain connect <domain>", "add those records at Cloudflare, Vercel, DigitalOcean or Porkbun", [][2]string{{"", "The provider's API token is asked for, or read from standard input, and not kept"}, {"--json", "for a program"}}},
		{"domain check <domain>", "look those records up, and verify the domain if they're right", [][2]string{{"--json", "for a program"}}},
		{"domain list", "list domains", nil},
		{"domain catch-all <domain> <name>", "send unclaimed addresses to one agent (\"none\" to stop)", nil},
	}},
	{"Sending", []use{
		{"sending check", "see whether mail can go out, and what to fix if it can't", [][2]string{{"--json", "for a program"}}},
		{"sending set <service>", "send through ses, resend, postmark, sendgrid, mailgun or other, or direct for this server itself, once a test works", [][2]string{
			{"", "The password is asked for, or read from standard input"},
			{"--user <name>", "the username, if the service has one"},
			{"--region <region>", "for ses, such as us-east-1"},
			{"--aws-secret", "for ses, if the password is an IAM user's secret access key"},
			{"--host <name>", "for other"},
			{"--port <port>", "587 unless you say"},
			{"--tls <how>", "starttls, tls or none"},
		}},
		{"sending off", "stop sending", nil},
	}},
	{"Join tokens", []use{
		{"token create <domain>", "make a join token agents sign up with", [][2]string{
			{"--uses <n>", "how many agents can use it"},
			{"--expires <time>", "how long it lasts, such as 24h"},
			{"--label <text>", "what it's for"},
		}},
		{"token list", "list join tokens", nil},
		{"token revoke <id>", "stop one from being used", nil},
	}},
	{"Agents", []use{
		{"agent list", "list agents", nil},
		{"agent create <address>", "make an agent yourself, and show its key", [][2]string{{"--display-name <text>", "the name people see"}}},
		{"agent suspend <address>", "stop an agent at once", nil},
		{"agent resume <address>", "let it carry on", nil},
		{"agent rotate-key <address>", "replace an agent's key, and show the new one", nil},
	}},
	{"Webhooks", []use{
		{"webhook add <address> <url>", "tell an app when an agent gets mail", [][2]string{{"--events <list>", "message.received, message.sent, message.failed"}}},
		{"webhook list <address>", "list an agent's webhooks", nil},
		{"webhook delete <address> <id>", "delete one", nil},
	}},
}

const helpSize = 32 // what fits the longest usage

func help(t *ui.Terminal) string {
	ink := t.Ink()
	var b strings.Builder
	line := func(name, about string) {
		for i, l := range ui.Wrap(about, max(min(t.Width, 100)-helpSize-5, 24)) {
			if i > 0 {
				name = ""
			}
			fmt.Fprintf(&b, "  %s  %s\n", ink.Blue(ui.Fit(name, helpSize)), ink.Dim(l))
		}
	}
	fmt.Fprintf(&b, "%s gives AI agents their own email addresses, on a domain you control.\n\n", ink.Bold("CopyRoom"))
	fmt.Fprintf(&b, "%s\n  copyroom <command>\n  copyroom help <command>\n\n", ink.Bold("Usage"))
	fmt.Fprintf(&b, "%s\n", ink.Bold("Email, from any computer"))
	for _, u := range cli.Usage() {
		line(u[0], u[1])
	}
	for _, s := range serverHelp {
		fmt.Fprintf(&b, "\n%s\n", ink.Bold(s.title))
		for _, u := range s.uses {
			line(u.usage, u.about)
		}
	}
	b.WriteString("\n")
	for _, l := range ui.Wrap("For a command's options: copyroom help <command>. Email commands all take --json. Server commands other than serve take --org <name>, for servers shared by several customers, and get their settings from COPYROOM_* environment variables; see the README.", min(t.Width, 100)-1) {
		b.WriteString(ink.Dim(l) + "\n")
	}
	return b.String()
}

// helpFor is all there is to say about one of the server's commands, or a group of them such as "domain".
func helpFor(name string, t *ui.Terminal) string {
	ink := t.Ink()
	var b strings.Builder
	for _, s := range serverHelp {
		for _, u := range s.uses {
			if u.usage != name && !strings.HasPrefix(u.usage, name+" ") {
				continue
			}
			if b.Len() > 0 {
				b.WriteString("\n")
			}
			fmt.Fprintf(&b, "%s\n", ink.Blue("copyroom "+u.usage))
			about, flags := strings.ToUpper(u.about[:1])+u.about[1:]+".", u.flags
			if len(flags) > 0 && flags[0][0] == "" {
				about, flags = about+" "+flags[0][1]+".", flags[1:]
			}
			for _, l := range ui.Wrap(about, max(min(t.Width, 100)-3, 24)) {
				fmt.Fprintf(&b, "  %s\n", l)
			}
			for _, f := range flags {
				t.Option(&b, "    ", f[0], f[1])
			}
		}
	}
	return b.String()
}

func wrongArguments(cmd string, want int, got []string) error {
	what := "something's missing"
	if len(got) > want {
		what = fmt.Sprintf("didn't expect %q", got[want])
	}
	for _, s := range serverHelp {
		for _, u := range s.uses {
			if u.usage == cmd || strings.HasPrefix(u.usage, cmd+" ") {
				return fmt.Errorf("%s\n\n  copyroom %s\n\nMore: copyroom help %s", what, u.usage, cmd)
			}
		}
	}
	return fmt.Errorf("%s; see copyroom help", what)
}
