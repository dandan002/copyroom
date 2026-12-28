package dashboard

import (
	"regexp"
	"strings"
)

// refusal is why an email didn't go, as its reader needs it.
type refusal struct {
	To    string // who it was for, or empty for everyone
	Text  string // what it means and what to do
	Short string // the reason in a few words, for a list
	Raw   string // the other server's own words
}

var smtpCode = regexp.MustCompile(`^(SMTP error \d{3}: )?(\d\.\d+\.\d+ )?`)

// Without a sending service, a reason starts with the recipient's mail server that gave it.
var saidBy = regexp.MustCompile(`^(gave up: )?\S+ said: `)

// explain reads a reason as it's stored: the address, then what the sending service said about it.
func explain(stored string) refusal {
	to, raw, ok := strings.Cut(stored, ": ")
	if !ok || !strings.Contains(to, "@") {
		to, raw = "", stored
	}
	who, direct := "The sending service", false
	said, gaveUp := strings.CutPrefix(raw, "gave up: ")
	if by := saidBy.FindString(raw); by != "" {
		who, direct, said = "The recipient's mail server", true, raw[len(by):]
	}
	r := refusal{To: to, Raw: raw, Text: who + " refused it."}
	r.Short = strings.TrimSpace(smtpCode.ReplaceAllString(said, ""))
	if r.Short == "" {
		r.Short = said
	}
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(strings.ToLower(said), w) {
				return true
			}
		}
		return false
	}
	switch {
	case has("doesn't take mail", "there's no mail server at", "is on a private network", "has no ipv4 address"):
		r.Short, r.Text = "Domain can't get mail", "Mail can't be delivered to this domain. Check the address."
	case has("couldn't look up "):
		r.Short, r.Text = "Couldn't find the mail server", "Couldn't look up the recipient's mail server after several tries."
	case has("the connection to "):
		r.Short, r.Text = "Couldn't connect", "Couldn't connect to the recipient's mail server after several tries. If this happens to everyone, your host may block outgoing port 25."
	case direct && has("ptr record", "reverse dns", "rdns", "reverse hostname", "5.7.25"):
		r.Short, r.Text = "Reverse DNS refused", "The recipient's mail server doesn't accept this server's reverse DNS. Check it at your host."
	case direct && has("spamhaus", "blocklist", "block list", "blacklist", "blocked using", "is listed", "reputation", "5.7.606"):
		r.Short, r.Text = "This server's address is blocked", "The recipient's mail server blocks this server's IP address, often because it's new or was used for spam before. The reason below may say how to ask for its removal. A sending service avoids this."
	case has("not verified"):
		r.Short, r.Text = "Not verified at the sending service", "The sending service hasn't verified this address or its domain. Verify it there, then send again."
	case has("signing in to the relay"):
		r.Short, r.Text = "Login refused", "The sending service refused the login. Check it in Sending."
	case has("mailbox unavailable", "user unknown", "unknown user", "no such user", "does not exist", "5.1.1"):
		r.Short, r.Text = "Mailbox doesn't exist", "This mailbox doesn't exist or can't get mail. Check the address."
	case has("too large", "5.3.4", "size limit"):
		r.Short, r.Text = "Too large", "The email is too large for "+strings.ToLower(who)+"."
	case gaveUp:
		r.Short, r.Text = "Gave up after several tries", who+" couldn't take it after several tries."
	}
	return r
}
