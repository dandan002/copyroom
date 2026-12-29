// Package dns says which records a domain needs and checks they're there.
package dns

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dandan002/copyroom/internal/config"
	"github.com/dandan002/copyroom/internal/store"
)

type Record struct {
	Type, Name, Value string
	// Required records must be found before the domain counts as verified.
	Required bool
	Why      string
}

type Check struct {
	Record
	OK    bool
	Found string // what's there instead, if it isn't right
	Asked bool   // whether anyone answered: not hearing back doesn't mean it's missing
}

// Wrong counts the records that are missing or different. Without an answer about every one, nobody knows.
func Wrong(checks []Check) (n int, known bool) {
	known = true
	for _, c := range checks {
		known = known && (c.OK || c.Asked)
		if !c.OK {
			n++
		}
	}
	return n, known
}

// Answered is whether a lookup got an answer, even if that was that there's nothing.
func Answered(err error) bool {
	var e *net.DNSError
	return err == nil || errors.As(err, &e) && e.IsNotFound
}

// Resolver is the part of net.Resolver used here.
type Resolver interface {
	LookupTXT(ctx context.Context, name string) ([]string, error)
}

type MXResolver interface {
	Resolver
	LookupMXHosts(ctx context.Context, name string) ([]string, error)
}

// Records are what a domain needs. Without a hostname, its mail is received by a service, which says what it wants.
func Records(d store.Domain, hostname string, relay config.Relay) []Record {
	// The proof goes by the same name as the domain's DKIM selector, so domains added when this was called mailsend keep
	// the records they have.
	all := []Record{
		{"TXT", "_" + d.DKIMSelector + "." + d.Name, d.DKIMSelector + "-verify=" + d.VerifyToken, true, "proves you own the domain"},
		{"TXT", d.DKIMSelector + "._domainkey." + d.Name, "v=DKIM1; k=rsa; p=" + d.DKIMPublic, true, "signs outgoing mail (DKIM)"},
		{"MX", d.Name, "10 " + hostname, false, "receives mail"},
		{"TXT", d.Name, relay.SPFRecord(hostname), false, "allows sending (SPF). Merge with any existing SPF record"},
		{"TXT", "_dmarc." + d.Name, "v=DMARC1; p=none", false, "sets the policy for mail that fails checks (DMARC)"},
	}
	if hostname != "" {
		return all
	}
	all = slices.DeleteFunc(all, func(r Record) bool { return r.Type == "MX" })
	for _, r := range d.ServiceRecords {
		why := "lets Resend send for the domain"
		if r.Type == "MX" && r.Name == d.Name {
			why = "receives mail"
		}
		all = append(all, Record{r.Type, r.Name, r.Value, false, why})
	}
	return all
}

// CheckAll looks every record up. The domain is verified when all the required ones are there.
func CheckAll(ctx context.Context, r MXResolver, d store.Domain, hostname string, relay config.Relay) (checks []Check, verified bool) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	records := Records(d, hostname, relay)
	checks = make([]Check, len(records))
	var wg sync.WaitGroup
	for i, rec := range records {
		wg.Go(func() { checks[i] = lookup(ctx, r, rec) })
	}
	wg.Wait()
	verified = true
	for _, c := range checks {
		verified = verified && (c.OK || !c.Required)
	}
	return checks, verified
}

func lookup(ctx context.Context, r MXResolver, rec Record) Check {
	c := Check{Record: rec}
	var others []string
	if rec.Type == "CNAME" {
		if r, ok := r.(interface {
			LookupAlias(ctx context.Context, name string) (string, error)
		}); ok {
			to, err := r.LookupAlias(ctx, rec.Name)
			c.Asked, c.OK = Answered(err), strings.EqualFold(to, rec.Value)
			if to != "" {
				others = append(others, to)
			}
		}
	} else if rec.Type == "MX" {
		_, want, _ := strings.Cut(rec.Value, " ")
		hosts, err := r.LookupMXHosts(ctx, rec.Name)
		c.Asked = Answered(err)
		for _, h := range hosts {
			h = strings.TrimSuffix(h, ".")
			c.OK = c.OK || strings.EqualFold(h, want)
			others = append(others, h)
		}
	} else {
		// A name can hold TXT records for other things, so only the same kind counts as this one gone wrong.
		kind := use(rec.Value)
		txts, err := r.LookupTXT(ctx, rec.Name)
		c.Asked = Answered(err)
		for _, t := range txts {
			c.OK = c.OK || matches(rec, t)
			if strings.HasPrefix(strings.ToLower(t), strings.ToLower(kind)) {
				others = append(others, t)
			}
		}
	}
	if !c.OK {
		c.Found = strings.Join(others, ", ")
	}
	return c
}

func matches(rec Record, found string) bool {
	f, want := squash(found), squash(rec.Value)
	if f == want {
		return true
	}
	switch {
	case strings.HasPrefix(want, "v=DKIM1"):
		return tag(f, "p") != "" && tag(f, "p") == tag(want, "p")
	case strings.HasPrefix(want, "v=DMARC1"):
		// Any policy the owner chose is fine.
		return strings.HasPrefix(f, "v=DMARC1")
	case strings.HasPrefix(rec.Value, "v=spf1"):
		// Theirs may allow more senders, but must allow ours.
		have := strings.Fields(found)
		if len(have) == 0 || have[0] != "v=spf1" {
			return false
		}
		for _, w := range strings.Fields(rec.Value)[1:] {
			if strings.HasSuffix(w, "all") {
				continue
			}
			in := false
			for _, h := range have {
				in = in || strings.EqualFold(h, w)
			}
			if !in {
				return false
			}
		}
		return true
	}
	return false
}

func tag(record, name string) string {
	for _, t := range strings.Split(record, ";") {
		if v, ok := strings.CutPrefix(t, name+"="); ok {
			return v
		}
	}
	return ""
}

func squash(s string) string { return strings.Join(strings.Fields(s), "") }
