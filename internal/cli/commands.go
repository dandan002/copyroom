package cli

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dandan002/copyroom/internal/secret"
	"github.com/dandan002/copyroom/internal/store"
	"github.com/dandan002/copyroom/internal/ui"
)

var commands map[string]command

func init() {
	commands = map[string]command{
		"login": {"login <server>", "sign up for an address, or use one you have", `
Give it a join token (msj_...) and a --name to sign up, or the key (ms_...) of an address you already have. Without
--token it asks for either, or reads it from standard input.

  copyroom login https://mail.example.com --token msj_... --name billing

To go without signing in, as in a container, set COPYROOM_URL and COPYROOM_KEY.`, 1, 1, login},
		"inbox": {"inbox", "list your mail, newest first", `
The number beside each email is what the other commands know it by. It never changes.`, 0, 0, inbox},
		"read": {"read <number>...", "show an email, and mark it read", "", 1, -1, read},
		"thread": {"thread <number>", "show the whole conversation an email is in", `
What others wrote stays unread until you read or answer it.`, 1, 1, thread},
		"wait": {"wait", "wait for unread mail, then list it", `
Returns at once if there's some already. Mail stays unread until you read, answer or mark it, so waiting again without
doing so returns the same mail. Leaves with status 2 if --for runs out first.

  copyroom wait --for 5m
  copyroom wait --follow --json | my-agent`, 0, 0, wait},
		"send": {"send <to> [text]", "send an email", `
Several people can be separated by commas. Without the text, it's read from standard input.

  copyroom send ana@example.com --subject "Invoice 42" "Hi Ana, it's attached." --attach invoice.pdf
  copyroom send ana@example.com --subject "Weekly report" < report.txt`, 1, 2, send},
		"reply": {"reply <number> [text]", "answer an email, in the same conversation", `
Goes to the sender only, unless you add --all. Without the text, it's read from standard input.`, 1, 2, reply},
		"save":   {"save <number>", "save an email's attachments", "", 1, 1, save},
		"mark":   {"mark read|unread <number>...", "mark mail read, or unread", "", 2, -1, mark},
		"whoami": {"whoami", "show your address", "", 0, 0, whoami},
		"use":    {"use <address>", "pick the address used when several are signed in", "", 1, 1, use},
		"logout": {"logout", "forget an address's key on this computer", `
The address goes on working for anyone else who has its key. If this is the only copy, whoever runs the server has to
replace the key before the address can be used again.`, 0, 0, logout},
	}
}

func login(f *flag.FlagSet) func(*call) error {
	token := f.String("token", "", "the join `token` you were given")
	name := f.String("name", "", "the `name` you want before the @")
	display := f.String("display-name", "", "the `name` people see beside your address")
	about := f.String("description", "", "`what` you do, for whoever runs the server")
	return func(c *call) error {
		server, err := serverURL(c.args[0])
		if err != nil {
			return err
		}
		if err := c.accounts().prepare(); err != nil {
			return err
		}
		if u, _ := url.Parse(server); u.Scheme == "http" && !local(u) {
			c.Warn("Careful: %s isn't encrypted, so anyone on the way can read your mail and key.", server)
		}
		given := *token
		if given == "" && c.Asks() {
			if given, err = c.Secret(c.ctx, "Join token or key", "msj_... or ms_..."); err != nil {
				return err
			}
		} else if given == "" {
			given = c.readLine()
		}
		given = strings.TrimSpace(given)
		api := newClient(server, "")
		a := account{Server: server, Key: given}
		joined := strings.HasPrefix(given, secret.JoinTokenPrefix)
		switch {
		case given == "":
			return errors.New("add --token with the join token you were given, or send a key to standard input")
		case joined:
			asked := *name == "" && c.Asks()
			for {
				if asked {
					if *name, err = c.Line(c.ctx, "Name before the @", "such as billing"); err != nil {
						return err
					}
				}
				if *name == "" {
					return errors.New("add --name with the name you want before the @, such as --name billing")
				}
				in := map[string]string{"name": *name, "join_token": given, "display_name": *display, "description": *about}
				// Not tried again: if the answer is lost, the name is taken.
				done := c.Wait("Signing up")
				err := api.call(c.ctx, http.MethodPost, "/v1/agents", in, &a, "")
				done()
				var no refusal
				if asked && errors.As(err, &no) && (no.code == "name_taken" || strings.HasPrefix(no.message, "name ")) {
					c.Failed(err)
					continue
				}
				if err != nil {
					return err
				}
				break
			}
			a.Server = server
		default:
			api.key = given
			done := c.Wait("Signing in")
			err := api.call(c.ctx, http.MethodGet, "/v1/me", nil, &a, "")
			done()
			if err != nil {
				return err
			}
			a.Server, a.Key = server, given
		}
		// Whoever's been the only one here stays the one used.
		if had, _ := c.accounts().list(); len(had) == 1 {
			if err := c.accounts().chooseFirst(had[0]); err != nil {
				return err
			}
		}
		if err := c.accounts().save(a); err != nil {
			// It won't be given again.
			if joined {
				return fmt.Errorf("signed up as %s, but its key couldn't be saved: %w\n\nKeep it yourself: %s", a.Address, err, a.Key)
			}
			return err
		}
		err = c.accounts().chooseFirst(a.Address)
		chosen, _ := c.accounts().chosen()
		if c.json {
			c.printJSON(map[string]any{"address": a.Address, "server": a.Server, "default": chosen == a.Address})
			return err
		}
		if joined {
			c.Done("Signed up as %s", a.Address)
		} else {
			c.Done("Signed in as %s", a.Address)
		}
		c.Note("Its key is kept in %s", c.accounts().path(a.Address))
		if chosen != "" && chosen != a.Address {
			c.Note("%s is still the one used here unless you say otherwise. For this one, add --as %s, or set COPYROOM_AS=%s", chosen, a.Address, a.Address)
		}
		return err
	}
}

func inbox(f *flag.FlagSet) func(*call) error {
	unread := f.Bool("unread", false, "only what you haven't read")
	sent := f.Bool("sent", false, "what you sent instead")
	all := f.Bool("all", false, "both ways")
	n := f.Int("n", 20, "how `many`, up to 100")
	before := f.String("before", "", "only older than this `number`")
	return func(c *call) error {
		api, err := c.client()
		if err != nil {
			return err
		}
		q := url.Values{"order": {"desc"}, "limit": {fmt.Sprint(*n)}, "direction": {"in"}}
		if *sent {
			q.Set("direction", "out")
		}
		if *all {
			q.Set("direction", "all")
		}
		if *unread {
			q.Set("unread", "true")
		}
		if *before != "" {
			q.Set("before", strings.TrimPrefix(*before, "#"))
		}
		ms, err := api.list(c.ctx, q, 0)
		if err != nil {
			return err
		}
		c.rows(ms)
		if len(ms) == 0 && !c.json {
			c.Note("Nothing here")
		}
		return nil
	}
}

// rows lists emails, one to a line.
func (c *call) rows(ms []email) {
	if c.json {
		for _, m := range ms {
			c.printJSON(m.raw)
		}
		return
	}
	type row struct{ n, mark, who, what, when string }
	var rs []row
	var nw, ww, tw int
	for _, m := range ms {
		r := row{n: fmt.Sprint(m.Seq), mark: " ", who: line(or(m.FromName, m.From)), what: or(line(m.Subject), "(no subject)"), when: ago(m.CreatedAt, c.now())}
		if m.Direction == "out" {
			r.who = "To " + line(strings.Join(m.To, ", "))
			if m.Status != "sent" {
				r.what += " (" + map[string]string{"queued": "waiting", "failed": "failed"}[m.Status] + ")"
			}
		} else if !m.Read {
			r.mark = "*"
		}
		rs = append(rs, r)
		nw, ww, tw = max(nw, len(r.n)), max(ww, ui.Columns(r.who)), max(tw, len(r.when))
	}
	subject := 0
	for _, r := range rs {
		subject = max(subject, ui.Columns(r.what))
	}
	if !c.PeopleOut {
		for _, r := range rs {
			c.print("%*s %s %s  %s  %s", nw, r.n, r.mark, ui.Fit(r.who, ww), ui.Fit(r.what, subject), r.when)
		}
		return
	}
	ink := c.Ink()
	ww = min(ww, max(12, c.Width/3))
	subject = max(10, min(subject, c.Width-nw-ww-tw-9))
	for _, r := range rs {
		mark, who, what := " ", ui.Fit(r.who, ww), ui.Fit(r.what, subject)
		if r.mark == "*" {
			mark, who, what = ink.Blue("●"), ink.Bold(who), ink.Bold(what)
		}
		c.print("%s %s  %s  %s  %s", mark, ink.Dim(fmt.Sprintf("%*s", nw, r.n)), who, what, ink.Dim(r.when))
	}
}

// body is an email's text, kept to a width that's easy to read for people.
func (c *call) body(text string) string {
	text = strings.TrimSpace(safe(text))
	if text == "" {
		text = c.Ink().Dim("(no text)")
	}
	if !c.PeopleOut {
		return text
	}
	var out []string
	for l := range strings.SplitSeq(text, "\n") {
		if n := min(c.Width-3, 96); ui.Columns(l) > n && n > 20 {
			out = append(out, ui.Wrap(l, n)...)
		} else {
			out = append(out, l)
		}
	}
	return "  " + strings.ReplaceAll(strings.Join(out, "\n"), "\n", "\n  ")
}

func or(s, otherwise string) string {
	if s == "" {
		return otherwise
	}
	return s
}

func read(f *flag.FlagSet) func(*call) error {
	peek := f.Bool("peek", false, "leave it unread")
	full := f.Bool("full", false, "with the older mail quoted below it")
	raw := f.Bool("raw", false, "the original source")
	return func(c *call) error {
		api, err := c.client()
		if err != nil {
			return err
		}
		for i, which := range c.args {
			m, err := api.message(c.ctx, which)
			if err != nil {
				return err
			}
			switch {
			case *raw:
				b, err := api.fetch(c.ctx, http.MethodGet, "/v1/messages/"+m.ID+"/raw", nil, "", 5*time.Minute)
				if err != nil {
					return err
				}
				if c.PeopleOut {
					b = []byte(safe(string(b)))
				}
				c.Out.Write(b)
			case c.json:
				c.printJSON(m.raw)
			default:
				if i > 0 {
					rule := strings.Repeat("-", 72)
					if c.PeopleOut {
						rule = "  " + c.Ink().Dim(strings.Repeat("─", max(min(c.Width-3, 72), 1)))
					}
					c.print("\n%s\n", rule)
				}
				c.show(m, *full)
			}
			if !*peek && !m.Read && m.Direction == "in" {
				if err := api.mark(c.ctx, m.ID, true); err != nil {
					return err
				}
			}
		}
		return nil
	}
}

func (c *call) show(m email, full bool) {
	field := func(name, value string) {
		if value != "" {
			if c.PeopleOut {
				c.Field(name, 7, value)
			} else {
				c.print("%s %s", ui.Fit(name, 8), value)
			}
		}
	}
	from := line(m.From)
	if m.FromName != "" {
		from = line(m.FromName) + " <" + from + ">"
	}
	field("From", from)
	field("To", line(strings.Join(m.To, ", ")))
	field("Cc", line(strings.Join(m.Cc, ", ")))
	field("Bcc", line(strings.Join(m.Bcc, ", ")))
	field("Date", m.CreatedAt.Local().Format("Mon 2 Jan 2006, 15:04"))
	field("Subject", c.Ink().Bold(or(line(m.Subject), "(no subject)")))
	if m.Direction == "in" {
		sender := "Not verified, so it could be forged"
		if m.SenderVerified {
			sender = "Verified"
		}
		if m.Automated {
			sender += ". Automated, so don't reply"
		}
		field("Sender", sender)
	} else if m.Status != "sent" || len(m.Refused) > 0 {
		field("Status", outcome(m.Message))
	}
	for i, a := range m.Attachments {
		name := "Files"
		if i > 0 {
			name = " "
		}
		field(name, fmt.Sprintf("%s (%s)", fileName(a.Filename, a.ContentType, i+1), size(a.Size)))
	}
	text := m.NewText
	if full || strings.TrimSpace(text) == "" {
		text = m.Text
	}
	c.print("\n%s", c.body(text))
	if n := len(m.Attachments); n > 0 {
		c.Note("\nTo save what's attached: copyroom save %d", m.Seq)
	}
	if !full && len(strings.TrimSpace(m.Text)) > len(strings.TrimSpace(text))+1 {
		c.Note("\nOlder mail is quoted below this. To see it: copyroom read %d --full", m.Seq)
	}
}

// outcome is how sending an email went, in words.
func outcome(m store.Message) string {
	why := line(strings.Join(m.Refused, "; "))
	if why == "" && m.Error != nil {
		why = line(*m.Error)
	}
	switch m.Status {
	case "sent":
		if why != "" {
			return "Sent, except: " + why
		}
		return "Sent"
	case "failed":
		return "Not sent: " + or(why, "it was refused")
	}
	if why != "" {
		return "Not sent yet, trying again soon: " + why
	}
	return "On its way"
}

func thread(f *flag.FlagSet) func(*call) error {
	return func(c *call) error {
		api, err := c.client()
		if err != nil {
			return err
		}
		m, err := api.message(c.ctx, c.args[0])
		if err != nil {
			return err
		}
		var t struct{ Messages []email }
		if err := api.call(c.ctx, http.MethodGet, "/v1/threads/"+m.ThreadID, nil, &t, ""); err != nil {
			return err
		}
		if c.json {
			c.rows(t.Messages)
			return nil
		}
		lead, ink := "", c.Ink()
		if c.PeopleOut {
			lead = "  "
		}
		c.print("%s", lead+ink.Bold(or(line(m.Subject), "(no subject)")))
		for _, m := range t.Messages {
			who := line(or(m.FromName, m.From))
			if m.Direction == "in" && !m.SenderVerified {
				who += " (not verified)"
			}
			if m.Direction == "out" && m.Status != "sent" {
				who += " (" + outcome(m.Message) + ")"
			}
			c.print("\n%s%s  %s\n%s", lead, ink.Bold(fmt.Sprintf("%d  %s", m.Seq, who)), ink.Dim(m.CreatedAt.Local().Format("2 Jan 2006, 15:04")), c.body(or(m.NewText, m.Text)))
		}
		return nil
	}
}

// longest is how long one request waits. Servers in between tend to give up at a minute.
const longest = 50 * time.Second

func wait(f *flag.FlagSet) func(*call) error {
	limit := f.Duration("for", 0, "give up after this `long`, such as 30s or 10m")
	follow := f.Bool("follow", false, "keep going, listing each new email once")
	return func(c *call) error {
		api, err := c.client()
		if err != nil {
			return err
		}
		if *limit < 0 {
			return errors.New("--for has to be a while, such as 30s or 10m")
		}
		var end time.Time
		if *limit > 0 {
			end = c.now().Add(*limit)
		}
		q := url.Values{"unread": {"true"}, "limit": {"100"}}
		var after int64
		if *follow {
			// What's unread already comes first, and then whatever arrives after all that's here now.
			latest, err := c.patiently(api, url.Values{"order": {"desc"}, "limit": {"1"}}, 0, end)
			if err != nil {
				return err
			}
			for {
				ms, err := c.patiently(api, q, 0, end)
				if err != nil {
					return err
				}
				if len(ms) == 0 {
					break
				}
				c.rows(ms)
				after = ms[len(ms)-1].Seq
				q.Set("after", fmt.Sprint(after))
			}
			if len(latest) > 0 {
				after = max(after, latest[0].Seq)
			}
			q = url.Values{"after": {fmt.Sprint(after)}, "limit": {"100"}}
		}
		for {
			left := longest
			if !end.IsZero() {
				left = min(left, end.Sub(c.now()))
			}
			ms, err := c.patiently(api, q, max(left, 0), end)
			if err != nil {
				return err
			}
			if len(ms) > 0 {
				c.rows(ms)
				if !*follow {
					return nil
				}
				q.Set("after", fmt.Sprint(ms[len(ms)-1].Seq))
			}
			if !end.IsZero() && !c.now().Before(end) {
				if *follow {
					return nil
				}
				if !c.json {
					c.Note("No new mail")
				}
				return NoMail
			}
		}
	}
}

// patiently lists mail however long the server's away, since what's waited for may come once it's back.
func (c *call) patiently(api *client, q url.Values, wait time.Duration, end time.Time) ([]email, error) {
	told := false
	for {
		done := func() {}
		if wait > 0 || told {
			done = c.WaitSince("Waiting for mail", c.began)
		}
		ms, err := api.list(c.ctx, q, wait)
		done()
		if err == nil || c.ctx.Err() != nil || !temporary(err) {
			return ms, err
		}
		if !told {
			c.Warn("%v. Still trying", err)
			told = true
		}
		pause := 10 * api.pause
		if !end.IsZero() {
			if left := end.Sub(c.now()); left <= 0 {
				return nil, err
			} else {
				pause, wait = min(pause, left), 0
			}
		}
		select {
		case <-time.After(pause):
		case <-c.ctx.Done():
			return nil, c.ctx.Err()
		}
	}
}

// content is what send and reply have in common.
type content struct {
	html, once string
	attach     paths
	quick      bool
}

func contentFlags(f *flag.FlagSet) *content {
	var in content
	f.Var(&in.attach, "attach", "a `file` to attach; can be given again")
	f.StringVar(&in.html, "html", "", "a `file` with the email as HTML")
	f.StringVar(&in.once, "once", "", "any `text` unique to this email: running this again with the same one won't send it twice")
	f.BoolVar(&in.quick, "no-wait", false, "don't wait to see whether it was sent")
	return &in
}

type attachment struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Content     []byte `json:"content"`
}

// fill puts an email's text and files into a request.
func (c *call) fill(in *content, body map[string]any, text []string) error {
	if in.html != "" {
		b, err := os.ReadFile(in.html)
		if err != nil {
			return err
		}
		body["html"] = string(b)
	}
	switch {
	case len(text) > 0 && text[0] != "-":
		body["text"] = text[0]
	case in.html == "" || len(text) > 0:
		if c.Asks() {
			c.Note("Write it here. Ctrl-D on an empty line sends it, and Ctrl-C stops.")
		}
		b, err := ui.UnlessStopped(c.ctx, func() ([]byte, error) { return io.ReadAll(c.In) })
		if err != nil {
			return err
		}
		body["text"] = string(b)
	}
	if t, _ := body["text"].(string); strings.TrimSpace(t) == "" && in.html == "" {
		return errors.New("there's nothing to send; put the text in quotes, or send it to standard input")
	}
	files := []attachment{}
	for _, path := range in.attach {
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		kind := mime.TypeByExtension(filepath.Ext(path))
		if strings.HasPrefix(kind, "message/") || strings.HasPrefix(kind, "multipart/") {
			kind = "application/octet-stream" // an email inside an email goes as a plain file
		} else if kind == "" {
			kind = http.DetectContentType(b)
		}
		files = append(files, attachment{filepath.Base(path), kind, b})
	}
	body["attachments"] = files
	return nil
}

func send(f *flag.FlagSet) func(*call) error {
	subject := f.String("subject", "", "the `subject`")
	var cc, bcc several
	f.Var(&cc, "cc", "`who` else gets it")
	f.Var(&bcc, "bcc", "`who` gets it without the others seeing")
	in := contentFlags(f)
	return func(c *call) error {
		var to several
		to.Set(c.args[0])
		if strings.TrimSpace(*subject) == "" && !c.Asks() {
			return errors.New("add --subject \"what it's about\"")
		}
		api, err := c.client()
		if err != nil {
			return err
		}
		if strings.TrimSpace(*subject) == "" {
			if *subject, err = c.Line(c.ctx, "Subject", ""); err != nil {
				return err
			}
			if *subject == "" {
				return errors.New("an email needs a subject")
			}
		}
		body := map[string]any{"to": to, "cc": cc, "bcc": bcc, "subject": *subject}
		if err := c.fill(in, body, c.args[1:]); err != nil {
			return err
		}
		return c.post(api, "/v1/messages", body, in)
	}
}

func reply(f *flag.FlagSet) func(*call) error {
	all := f.Bool("all", false, "to everyone else on it too")
	in := contentFlags(f)
	return func(c *call) error {
		api, err := c.client()
		if err != nil {
			return err
		}
		m, err := api.message(c.ctx, c.args[0])
		if err != nil {
			return err
		}
		body := map[string]any{"reply_all": *all}
		if err := c.fill(in, body, c.args[1:]); err != nil {
			return err
		}
		return c.post(api, "/v1/messages/"+m.ID+"/reply", body, in)
	}
}

// post sends an email and says how it went.
func (c *call) post(api *client, path string, body map[string]any, in *content) error {
	key := in.once
	if key == "" {
		// So a dropped connection can be tried again without sending two.
		key = "cli-" + rand.Text()
	}
	var m email
	done := c.Wait("Sending")
	err := api.call(c.ctx, http.MethodPost, path, body, &m, key)
	if err == nil && !in.quick {
		m = c.settle(api, m)
	}
	done()
	if err != nil {
		return err
	}
	if c.json {
		c.printJSON(m.raw)
		if m.Status == "failed" {
			return Exit(1)
		}
		return nil
	}
	to := line(strings.Join(slices.Concat(m.To, m.Cc, m.Bcc), ", "))
	if all, _ := c.accounts().list(); len(all) > 1 && c.Env("COPYROOM_KEY") == "" {
		to += " from " + line(m.From)
	}
	switch {
	case m.Status == "failed":
		return fmt.Errorf("%s", strings.ToLower(outcome(m.Message)[:1])+outcome(m.Message)[1:])
	case m.Status == "sent":
		c.Done("Sent to %s (%d)", to, m.Seq)
		for _, r := range m.Refused {
			c.Warn("Refused: %s", line(r))
		}
	case m.Error != nil:
		c.print("Not sent to %s yet, trying again soon: %s. To see how it went: copyroom read %d", to, line(*m.Error), m.Seq)
	default:
		c.print("On its way to %s (%d)", to, m.Seq)
	}
	return nil
}

// settle waits a little to see whether an email could be handed on.
func (c *call) settle(api *client, m email) email {
	ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
	defer cancel()
	for pause := 150 * time.Millisecond; m.Status == "queued" && m.Error == nil; pause = min(2*pause, 2*time.Second) {
		select {
		case <-time.After(pause):
		case <-ctx.Done():
			return m
		}
		var now email
		if err := api.call(ctx, http.MethodGet, "/v1/messages/"+m.ID, nil, &now, ""); err != nil {
			return m
		}
		m = now
	}
	return m
}

func save(f *flag.FlagSet) func(*call) error {
	dir := f.String("to", ".", "the `folder` to save them in")
	return func(c *call) error {
		api, err := c.client()
		if err != nil {
			return err
		}
		m, err := api.message(c.ctx, c.args[0])
		if err != nil {
			return err
		}
		if len(m.Attachments) == 0 {
			return fmt.Errorf("nothing's attached to %d", m.Seq)
		}
		for i, a := range m.Attachments {
			b, err := api.fetch(c.ctx, http.MethodGet, "/v1/messages/"+m.ID+"/attachments/"+a.ID, nil, "", 5*time.Minute)
			if err != nil {
				return err
			}
			path, err := saveAs(*dir, fileName(a.Filename, a.ContentType, i+1), b)
			if err != nil {
				return err
			}
			if c.json {
				c.printJSON(map[string]any{"path": path, "content_type": a.ContentType, "size": len(b)})
			} else {
				if c.PeopleOut {
					c.Done("Saved %s", path)
				} else {
					c.print("%s", path)
				}
			}
		}
		return nil
	}
}

// saveAs writes a new file, never over one that's there.
func saveAs(dir, name string, b []byte) (string, error) {
	ext := filepath.Ext(name)
	for n := 1; ; n++ {
		path := filepath.Join(dir, name)
		if n > 1 {
			path = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), n, ext))
		}
		w, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) && n < 1000 {
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = w.Write(b)
		if e := w.Close(); err == nil {
			err = e
		}
		return path, err
	}
}

func mark(f *flag.FlagSet) func(*call) error {
	return func(c *call) error {
		if c.args[0] != "read" && c.args[0] != "unread" {
			return fmt.Errorf("mail can be marked read or unread, not %q", c.args[0])
		}
		api, err := c.client()
		if err != nil {
			return err
		}
		for _, which := range c.args[1:] {
			m, err := api.message(c.ctx, which)
			if err == nil {
				err = api.mark(c.ctx, m.ID, c.args[0] == "read")
			}
			if err != nil {
				return err
			}
		}
		return nil
	}
}

func whoami(f *flag.FlagSet) func(*call) error {
	return func(c *call) error {
		a, err := c.account()
		if err != nil {
			return err
		}
		var me store.Agent
		if err := newClient(a.Server, a.Key).call(c.ctx, http.MethodGet, "/v1/me", nil, &me, ""); err != nil {
			return err
		}
		if c.json {
			c.printJSON(map[string]any{"address": me.Address, "display_name": me.DisplayName, "description": me.Description, "server": a.Server})
			return nil
		}
		if c.PeopleOut {
			c.Copy(me.Address)
		} else {
			c.print("%s", me.Address)
		}
		c.Note("on %s", a.Server)
		all, _ := c.accounts().list()
		if others := slices.DeleteFunc(all, func(s string) bool { return s == me.Address }); len(others) > 0 {
			c.Note("Also signed in here: %s", strings.Join(others, ", "))
		}
		return nil
	}
}

func use(f *flag.FlagSet) func(*call) error {
	return func(c *call) error {
		a, err := c.accounts().find(c.args[0])
		if err != nil {
			return err
		}
		if err := c.accounts().choose(a); err != nil {
			return err
		}
		c.Note("Using %s from now on", a)
		return nil
	}
}

func logout(f *flag.FlagSet) func(*call) error {
	yes := f.Bool("yes", false, "don't ask first")
	return func(c *call) error {
		as := c.as
		var err error
		if as != "" {
			as, err = c.accounts().find(as)
		} else if as, err = c.accounts().chosen(); err == nil && as == "" {
			err = errSignedOut
		}
		if err != nil {
			return err
		}
		if !*yes {
			if !c.Asks() {
				return fmt.Errorf("this may be the only copy of the key for %s; add --yes to forget it", as)
			}
			forget, err := c.Confirm(c.ctx, fmt.Sprintf("Forget the key for %s? This may be the only copy.", as))
			if err != nil {
				return err
			}
			if !forget {
				c.Note("Kept")
				return Exit(1)
			}
		}
		if err := c.accounts().remove(as); err != nil {
			return err
		}
		c.Note("Forgot %s", as)
		return nil
	}
}
