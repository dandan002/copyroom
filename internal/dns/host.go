package dns

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Host is a DNS provider whose records CopyRoom can change, given a token.
type Host struct {
	ID, Name string
	// Token is what the provider calls what it wants, and Secret the second one, if there are two.
	Token, Secret string
	// Link is where to make one, and Hint what it has to allow.
	Link, Hint string

	open func(api, string) account
}

// Hosts are the providers records can be added at.
var Hosts = []Host{
	{ID: "cloudflare", Name: "Cloudflare", Token: "API token", Hint: "The link fills in the permissions.",
		Link: "https://dash.cloudflare.com/profile/api-tokens?permissionGroupKeys=%5B%7B%22key%22%3A%22zone%22%2C%22type%22%3A%22read%22%7D%2C%7B%22key%22%3A%22dns%22%2C%22type%22%3A%22edit%22%7D%5D&accountId=%2A&zoneId=all&name=CopyRoom",
		open: func(a api, zone string) account { return &cloudflare{api: a, zone: zone} }},
	{ID: "vercel", Name: "Vercel", Token: "Access token", Hint: "Choose the team that has the domain, and a short expiry.", Link: "https://vercel.com/account/settings/tokens",
		open: func(a api, zone string) account { return &vercel{api: a, zone: zone} }},
	{ID: "digitalocean", Name: "DigitalOcean", Token: "Personal access token", Hint: "Choose custom scopes, and all of domain.", Link: "https://cloud.digitalocean.com/account/api/tokens",
		open: func(a api, zone string) account { return digitalocean{a, zone} }},
	{ID: "porkbun", Name: "Porkbun", Token: "API key", Secret: "Secret key", Hint: "Turn on API access for the domain too, in its details.", Link: "https://porkbun.com/account/api",
		open: func(a api, zone string) account { return porkbun{a, zone} }},
}

// HostOf is who runs a domain's DNS, going by its name servers, if it's one of Hosts.
func HostOf(servers []string) (Host, bool) {
	name, _ := Provider(servers)
	for _, h := range Hosts {
		if h.Name == name {
			return h, true
		}
	}
	return Host{}, false
}

// Outcome is what became of a record that was asked for.
type Outcome struct {
	Record
	// Did is added, changed, there, left or failed.
	Did string
	// Note is why, for those left alone or failed.
	Note string
}

// OK is whether the record is right now.
func (o Outcome) OK() bool { return o.Did != "left" && o.Did != "failed" }

// entry is a record as a provider has it, with its whole name.
type entry struct {
	id, kind, name, value string
	priority              int
}

type account interface {
	// list has at least the records with these names.
	list(ctx context.Context, names []string) ([]entry, error)
	// put makes a record, or changes the one with its id.
	put(ctx context.Context, e entry) error
}

// NewClient is for talking to providers. It never follows a redirect, which would take the token along.
func NewClient() *http.Client {
	return &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// Add puts records in a zone. What's there for other things stays: only CopyRoom's own records are replaced, and an SPF
// record has what's missing added to it.
func (h Host) Add(ctx context.Context, client *http.Client, token, secret, zone string, records []Record) ([]Outcome, error) {
	if token == "" || h.Secret != "" && secret == "" {
		return nil, errors.New("enter the " + strings.ToLower(h.Token) + map[bool]string{true: " and the " + strings.ToLower(h.Secret)}[h.Secret != ""])
	}
	a := h.open(api{client: client, host: h.Name, token: token, secret: secret}, zone)
	var names []string
	for _, r := range records {
		names = append(names, r.Name)
	}
	there, err := a.list(ctx, unique(names))
	if err != nil {
		return nil, err
	}
	var all []Outcome
	for _, r := range records {
		o := Outcome{Record: r}
		var e entry
		if e, o.Did, o.Note = plan(r, there); e.kind != "" {
			if err := a.put(ctx, e); err != nil {
				o.Did, o.Note = "failed", err.Error()
			} else {
				there = append(there, e)
			}
		}
		all = append(all, o)
	}
	return all, nil
}

func unique(names []string) (out []string) {
	seen := map[string]bool{}
	for _, n := range names {
		if !seen[n] {
			seen[n], out = true, append(out, n)
		}
	}
	return out
}

// plan is what to write to have a record, if anything.
func plan(r Record, there []entry) (e entry, did, note string) {
	e = entry{kind: r.Type, name: r.Name, value: r.Value}
	if r.Type == "MX" {
		priority, value, _ := strings.Cut(r.Value, " ")
		e.priority, _ = strconv.Atoi(priority)
		e.value = value
	}
	var same []entry // of the same type, and for TXT the same use
	for _, t := range there {
		if !strings.EqualFold(t.name, r.Name) {
			continue
		}
		address := t.kind == "A" || t.kind == "AAAA" || t.kind == "ALIAS"
		switch {
		case (t.kind == "CNAME") != (r.Type == "CNAME"):
			if t.kind == "CNAME" {
				return entry{}, "left", "There's a CNAME record at " + r.Name + ", which allows no others. Remove it, or use another subdomain."
			}
			return entry{}, "left", "There are other records at " + r.Name + ", which a CNAME doesn't allow."
		case r.Type == "A" && t.kind == "A" && t.value == r.Value:
			return entry{}, "there", ""
		case r.Type == "A" && address:
			return entry{}, "left", r.Name + " already points somewhere."
		case t.kind != r.Type:
			continue
		case r.Type == "TXT":
			t.value = unquote(t.value)
			if matches(r, t.value) {
				return entry{}, "there", ""
			}
			if !strings.HasPrefix(strings.ToLower(t.value), strings.ToLower(use(r.Value))) {
				continue
			}
		case strings.EqualFold(strings.TrimSuffix(t.value, "."), e.value):
			return entry{}, "there", ""
		}
		same = append(same, t)
	}
	if len(same) == 0 {
		return e, "added", ""
	}
	switch {
	case r.Type == "MX":
		return entry{}, "left", r.Name + " gets its mail at " + same[0].value + ". Replacing that would move all of it here."
	case r.Type == "CNAME":
		return entry{}, "left", r.Name + " points to " + same[0].value + "."
	case strings.HasPrefix(r.Value, "v=spf1"):
		if len(same) > 1 {
			return entry{}, "left", "There are " + strconv.Itoa(len(same)) + " SPF records at " + r.Name + ", and only one is allowed. Merge them first."
		}
		e.value = mergeSPF(same[0].value, r.Value)
	}
	e.id = same[0].id
	return e, "changed", ""
}

// use is the part of a TXT record's value that says what it's for.
func use(value string) string {
	kind := strings.FieldsFunc(value, func(r rune) bool { return r == ' ' || r == ';' })[0]
	if !strings.HasPrefix(kind, "v=") {
		kind, _, _ = strings.Cut(kind, "=")
		kind += "="
	}
	return kind
}

// mergeSPF adds what ours allows to theirs, before the part about everyone else.
func mergeSPF(theirs, ours string) string {
	have := strings.Fields(theirs)
	at := len(have)
	for i, h := range have {
		if l := strings.ToLower(h); strings.TrimLeft(l, "+-~?") == "all" || strings.HasPrefix(l, "redirect=") {
			at = i
			break
		}
	}
	var add []string
	for _, w := range strings.Fields(ours)[1:] {
		if strings.HasSuffix(w, "all") || containsFold(have, w) {
			continue
		}
		add = append(add, w)
	}
	return strings.Join(append(append(append([]string{}, have[:at]...), add...), have[at:]...), " ")
}

func containsFold(all []string, s string) bool {
	for _, a := range all {
		if strings.EqualFold(a, s) {
			return true
		}
	}
	return false
}

// unquote takes a TXT value the way it's in a zone file, one or more quoted strings, and joins them.
func unquote(s string) string {
	if len(s) < 2 || s[0] != '"' {
		return s
	}
	var b strings.Builder
	in := false
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '\\' && in && i+1 < len(s):
			i++
			b.WriteByte(s[i])
		case s[i] == '"':
			in = !in
		case in:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// relative is a whole name as the part before its zone, or nothing for the zone itself.
func relative(name, zone string) string {
	return strings.TrimSuffix(strings.TrimSuffix(name, zone), ".")
}

func absolute(name, zone string) string {
	if name == "" || name == "@" {
		return zone
	}
	return name + "." + zone
}

// --- providers

type api struct {
	client              *http.Client
	host, token, secret string
}

// refusal is a provider's no.
type refusal struct {
	status     int
	host, text string
}

func (r refusal) Error() string {
	switch {
	case r.status == 401:
		return r.host + " doesn't accept that key: " + r.text
	case r.status == 403:
		return "that key isn't allowed to do this at " + r.host + ": " + r.text
	}
	return r.host + " said: " + r.text
}

func (a api) call(ctx context.Context, method, address string, body, into any) error {
	var r io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, address, r)
	if err != nil {
		return err
	}
	if a.secret != "" {
		req.Header.Set("X-API-Key", a.token)
		req.Header.Set("X-Secret-API-Key", a.secret)
	} else {
		req.Header.Set("Authorization", "Bearer "+a.token)
	}
	req.Header.Set("User-Agent", "CopyRoom")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := a.client.Do(req)
	if err != nil {
		return fmt.Errorf("couldn't reach %s: %w", a.host, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return fmt.Errorf("couldn't reach %s: %w", a.host, err)
	}
	if res.StatusCode/100 != 2 {
		return refusal{res.StatusCode, a.host, said(raw, res.Status)}
	}
	if into == nil {
		return nil
	}
	if err := json.Unmarshal(raw, into); err != nil {
		return fmt.Errorf("%s gave an answer that makes no sense: %w", a.host, err)
	}
	return nil
}

// said finds the words in an error, which each provider keeps somewhere else.
func said(raw []byte, status string) string {
	var e struct {
		Message string
		Error   json.RawMessage
		Errors  json.RawMessage
	}
	json.Unmarshal(raw, &e)
	var one struct{ Message string }
	var many []struct{ Message string }
	json.Unmarshal(e.Error, &one)
	json.Unmarshal(e.Errors, &many)
	text := cmp.Or(e.Message, one.Message)
	if text == "" && len(many) > 0 {
		text = many[0].Message
	}
	text = strings.Join(strings.Fields(strings.ToValidUTF8(cmp.Or(text, status), "")), " ")
	if r := []rune(text); len(r) > 200 {
		text = string(r[:200]) + "…"
	}
	return text
}

type cloudflare struct {
	api
	zone, id string
}

const cloudflareAPI = "https://api.cloudflare.com/client/v4/zones"

func (c *cloudflare) list(ctx context.Context, names []string) ([]entry, error) {
	var zones struct{ Result []struct{ ID string } }
	if err := c.call(ctx, "GET", cloudflareAPI+"?name="+url.QueryEscape(c.zone), nil, &zones); err != nil {
		return nil, err
	}
	if len(zones.Result) == 0 {
		return nil, fmt.Errorf("that token can't see %s at Cloudflare: make one that includes it, from the account it's in", c.zone)
	}
	c.id = zones.Result[0].ID
	var all []entry
	for _, n := range names {
		var found struct {
			Result []struct {
				ID, Type, Name, Content string
				Priority                int
			}
		}
		if err := c.call(ctx, "GET", cloudflareAPI+"/"+c.id+"/dns_records?per_page=100&name.exact="+url.QueryEscape(n), nil, &found); err != nil {
			return nil, err
		}
		for _, r := range found.Result {
			all = append(all, entry{r.ID, r.Type, r.Name, r.Content, r.Priority})
		}
	}
	return all, nil
}

func (c *cloudflare) put(ctx context.Context, e entry) error {
	body := map[string]any{"type": e.kind, "name": e.name, "content": e.value}
	if e.kind == "TXT" {
		body["content"] = Quote(e.value)
	}
	if e.kind == "MX" {
		body["priority"] = e.priority
	}
	if e.id != "" {
		return c.call(ctx, "PATCH", cloudflareAPI+"/"+c.id+"/dns_records/"+url.PathEscape(e.id), body, nil)
	}
	body["ttl"] = 1 // automatic
	if e.kind == "A" || e.kind == "CNAME" {
		// Its proxy doesn't pass mail.
		body["proxied"] = false
	}
	return c.call(ctx, "POST", cloudflareAPI+"/"+c.id+"/dns_records", body, nil)
}

// Quote writes a TXT value the way it's in a zone file. A string there holds 255 bytes, and a long value is several.
func Quote(value string) string {
	var parts []string
	for v := value; v != ""; {
		n := min(len(v), 255)
		parts, v = append(parts, `"`+v[:n]+`"`), v[n:]
	}
	return strings.Join(parts, " ")
}

type vercel struct {
	api
	zone, team string
}

const vercelAPI = "https://api.vercel.com"

// at is an address with the team that has the domain.
func (v *vercel) at(path string, query url.Values) string {
	if query == nil {
		query = url.Values{}
	}
	if v.team != "" {
		query.Set("teamId", v.team)
	}
	return vercelAPI + path + "?" + query.Encode()
}

func (v *vercel) list(ctx context.Context, _ []string) ([]entry, error) {
	// A token can be for several teams, and only one has the domain.
	err := v.call(ctx, "GET", v.at("/v5/domains/"+url.PathEscape(v.zone), nil), nil, nil)
	if no, ok := errors.AsType[refusal](err); ok && (no.status == 403 || no.status == 404) {
		var teams struct{ Teams []struct{ ID string } }
		if v.call(ctx, "GET", v.at("/v2/teams", url.Values{"limit": {"100"}}), nil, &teams) == nil {
			for _, t := range teams.Teams {
				v.team = t.ID
				if err = v.call(ctx, "GET", v.at("/v5/domains/"+url.PathEscape(v.zone), nil), nil, nil); err == nil {
					break
				}
			}
		}
		if err != nil {
			return nil, fmt.Errorf("that token can't see %s at Vercel: make one for the team that has it", v.zone)
		}
	}
	if err != nil {
		return nil, err
	}
	var all []entry
	query := url.Values{"limit": {"100"}}
	for range 100 {
		var found struct {
			Records []struct {
				ID, Type, Name, Value string
				MXPriority            int
			}
			Pagination struct{ Next *int64 }
		}
		if err := v.call(ctx, "GET", v.at("/v5/domains/"+url.PathEscape(v.zone)+"/records", query), nil, &found); err != nil {
			return nil, err
		}
		for _, r := range found.Records {
			if r.Type == "MX" {
				// It can come with its priority in front.
				if _, host, ok := strings.Cut(r.Value, " "); ok {
					r.Value = host
				}
			}
			all = append(all, entry{r.ID, r.Type, absolute(r.Name, v.zone), r.Value, r.MXPriority})
		}
		if found.Pagination.Next == nil {
			return all, nil
		}
		query.Set("until", strconv.FormatInt(*found.Pagination.Next, 10))
	}
	return nil, errors.New("there are too many records at Vercel to look through")
}

func (v *vercel) put(ctx context.Context, e entry) error {
	body := map[string]any{"type": e.kind, "name": relative(e.name, v.zone), "value": e.value}
	if e.kind == "MX" {
		body["mxPriority"] = e.priority
	}
	if e.id != "" {
		return v.call(ctx, "PATCH", v.at("/v1/domains/records/"+url.PathEscape(e.id), nil), body, nil)
	}
	return v.call(ctx, "POST", v.at("/v2/domains/"+url.PathEscape(v.zone)+"/records", nil), body, nil)
}

type digitalocean struct {
	api
	zone string
}

func (d digitalocean) at(rest string) string {
	return "https://api.digitalocean.com/v2/domains/" + url.PathEscape(d.zone) + "/records" + rest
}

func (d digitalocean) list(ctx context.Context, names []string) ([]entry, error) {
	var all []entry
	for _, n := range names {
		var found struct {
			Records []struct {
				ID         int64 `json:"id"`
				Type, Data string
				Priority   *int
			} `json:"domain_records"`
		}
		if err := d.call(ctx, "GET", d.at("?per_page=200&name="+url.QueryEscape(n)), nil, &found); err != nil {
			return nil, err
		}
		for _, r := range found.Records {
			e := entry{id: strconv.FormatInt(r.ID, 10), kind: r.Type, name: n, value: r.Data}
			if r.Priority != nil {
				e.priority = *r.Priority
			}
			if r.Data == "@" {
				e.value = d.zone
			}
			all = append(all, e)
		}
	}
	return all, nil
}

func (d digitalocean) put(ctx context.Context, e entry) error {
	body := map[string]any{"type": e.kind, "name": cmp.Or(relative(e.name, d.zone), "@"), "data": e.value}
	if e.kind == "MX" {
		body["priority"] = e.priority
	}
	if e.kind == "MX" || e.kind == "CNAME" {
		// Without the dot it's taken to be a name in this zone.
		body["data"] = strings.TrimSuffix(e.value, ".") + "."
	}
	if e.id != "" {
		return d.call(ctx, "PATCH", d.at("/"+e.id), body, nil)
	}
	body["ttl"] = 300
	return d.call(ctx, "POST", d.at(""), body, nil)
}

type porkbun struct {
	api
	zone string
}

const porkbunAPI = "https://api.porkbun.com/api/json/v3/dns/"

func (p porkbun) list(ctx context.Context, _ []string) ([]entry, error) {
	var found struct {
		Records []struct {
			ID, Type, Name, Content string
			Prio                    *string
		}
	}
	if err := p.call(ctx, "GET", porkbunAPI+"retrieve/"+url.PathEscape(p.zone), nil, &found); err != nil {
		return nil, err
	}
	var all []entry
	for _, r := range found.Records {
		e := entry{id: r.ID, kind: r.Type, name: r.Name, value: r.Content}
		if r.Prio != nil {
			e.priority, _ = strconv.Atoi(*r.Prio)
		}
		all = append(all, e)
	}
	return all, nil
}

func (p porkbun) put(ctx context.Context, e entry) error {
	// The keys go in the body too: its description of itself asks for them there when writing.
	body := map[string]any{"apikey": p.token, "secretapikey": p.secret, "type": e.kind, "name": relative(e.name, p.zone), "content": e.value}
	if e.kind == "MX" {
		body["prio"] = e.priority
	}
	if e.id != "" {
		return p.call(ctx, "POST", porkbunAPI+"edit/"+url.PathEscape(p.zone)+"/"+url.PathEscape(e.id), body, nil)
	}
	body["ttl"] = 600
	return p.call(ctx, "POST", porkbunAPI+"create/"+url.PathEscape(p.zone), body, nil)
}
