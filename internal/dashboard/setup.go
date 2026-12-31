package dashboard

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dandan002/copyroom/internal/api"
	"github.com/dandan002/copyroom/internal/config"
	"github.com/dandan002/copyroom/internal/dns"
	"github.com/dandan002/copyroom/internal/ops"
	"github.com/dandan002/copyroom/internal/outbound"
	"github.com/dandan002/copyroom/internal/relay"
	"github.com/dandan002/copyroom/internal/store"
)

// step is one of the things to do before agents can email.
type step struct {
	Number          int
	ID, Title, Text string
	Done, Now       bool // Now is the first that isn't done
	Waiting         bool // for someone else
	Auto            bool // CopyRoom can do it
}

type bar struct {
	Date           time.Time
	Received, Sent int
	In, Out        float64 // of the chart's height, in percent
	Label          bool
}

func (d *Dashboard) overview(w http.ResponseWriter, r *http.Request) error {
	return d.overviewPage(w, r, http.StatusOK, "", nil)
}

// overviewPage has what was typed for the first domain, and what's wrong with it.
func (d *Dashboard) overviewPage(w http.ResponseWriter, r *http.Request, status int, typed string, problem error) error {
	ctx := r.Context()
	t, err := d.store.Totals(ctx, d.org)
	if err != nil {
		return err
	}
	domains, err := d.store.Domains(ctx, d.org)
	if err != nil {
		return err
	}
	also := ""
	if s := serviceFor(d.sending.Get()); s != "" && !relay.CanRegister(d.sending.Get()) {
		also = "And add the domain to " + s + "."
	}
	steps := []step{
		{ID: "domain", Title: "Add a domain", Text: "Already get mail there? Use a subdomain.", Done: t.Domains > 0},
		{ID: "dns", Title: "Add the DNS records", Text: also, Done: t.Verified > 0},
		{ID: "invite", Title: "Invite an agent", Done: t.Agents > 0},
	}
	if t.Tokens > 0 {
		steps[2].Text, steps[2].Waiting = "Invite created. Waiting for an agent to use it.", true
	}
	if len(domains) > 0 && t.Verified == 0 {
		if zone, h, ok := d.hostOf(ctx, domains[0].Name); ok {
			steps[1].Text, steps[1].Auto = strings.TrimSpace("CopyRoom can add them for you: "+zone+" is at "+h.Name+". "+also), true
		}
	}
	// The server sends mail itself unless that's been turned off.
	if !d.sending.Get().Enabled() {
		steps = slices.Insert(steps, 1, step{ID: "sending", Title: "Turn on sending", Text: "From this server, or through a service."})
	}
	// While setting up, mail that can't go out is a step. Afterwards it's a warning, as mail that may be refused always
	// is, so that it doesn't hold up the other steps.
	blocked, cant := d.directProblem(ctx)
	if cant && blocked.StopsMail() && slices.ContainsFunc(steps, func(s step) bool { return !s.Done }) {
		steps = slices.Insert(steps, 1, step{ID: "fix-sending", Title: "Make sending work", Text: blocked.Do})
		cant = false
	}
	finished := true
	for i := range steps {
		steps[i].Number = i + 1
		if !steps[i].Done && finished {
			steps[i].Now, finished = true, false
		}
	}
	data := map[string]any{"Steps": steps, "Finished": finished, "Totals": t, "Domains": domains, "Entry": entryOf(typed, problem)}
	if cant {
		data["Blocked"] = blocked
	}
	if len(domains) > 0 {
		data["Domain"] = domains[0]
	}
	if t.Messages > 0 {
		days, err := d.store.Days(ctx, d.org, zoneOf(r).String(), 14)
		if err != nil {
			return err
		}
		bars, top, in, out := chart(days)
		data["Bars"], data["Top"], data["Half"], data["Received"], data["Sent"] = bars, top, top/2, in, out
		if data["Emails"], err = d.store.Emails(ctx, d.org, store.EmailFilter{Limit: 8}); err != nil {
			return err
		}
	}
	return d.render(w, r, status, "overview", view{Nav: "overview", Title: "Overview", D: data})
}

func chart(days []store.Day) (bars []bar, top, in, out int) {
	most := 0
	for _, day := range days {
		most = max(most, day.Received, day.Sent)
		in, out = in+day.Received, out+day.Sent
	}
	// A round number at the top, whose half is whole.
	top = 4
	for unit := 1; top < most; unit *= 10 {
		for _, n := range []int{4, 6, 8, 10, 12, 16, 20, 30} {
			if top = n * unit; top >= most {
				break
			}
		}
	}
	for i, day := range days {
		bars = append(bars, bar{day.Date, day.Received, day.Sent, 100 * float64(day.Received) / float64(top), 100 * float64(day.Sent) / float64(top), i%3 == 1 || i == len(days)-1})
	}
	return bars, top, in, out
}

// --- domains

func (d *Dashboard) domains(w http.ResponseWriter, r *http.Request) error {
	return d.domainList(w, r, http.StatusOK, "", nil)
}

func (d *Dashboard) domainList(w http.ResponseWriter, r *http.Request, status int, typed string, problem error) error {
	ds, err := d.store.Domains(r.Context(), d.org)
	if err != nil {
		return err
	}
	agents, err := d.store.AgentRows(r.Context(), d.org)
	if err != nil {
		return err
	}
	on := map[string]int{}
	for _, a := range agents {
		on[a.DomainID]++
	}
	return d.render(w, r, status, "domains", view{Nav: "domains", Title: "Domains", D: map[string]any{"Domains": ds, "Agents": on, "Entry": entryOf(typed, problem)}})
}

// entry is the form for a new domain: what was typed, and what's wrong with it.
type entry struct {
	Typed, Problem string
	// Anyway is a name that may be used in spite of the problem.
	Anyway string
}

func entryOf(typed string, problem error) entry {
	e := entry{Typed: typed}
	if problem == nil {
		return e
	}
	e.Problem = problem.Error()
	if doubt, ok := errors.AsType[ops.Doubt](problem); ok {
		e.Anyway = typed
		if doubt.Instead != "" {
			e.Typed = doubt.Instead
		}
	}
	return e
}

func (d *Dashboard) addDomain(w http.ResponseWriter, r *http.Request) error {
	typed := r.PostFormValue("domain")
	if anyway := r.PostFormValue("anyway"); anyway != "" {
		typed = anyway
	} else {
		if doubt, ok := errors.AsType[ops.Doubt](ops.Consider(r.Context(), d.dns, d.cfg.Hostname, typed)); ok {
			if r.PostFormValue("from") == "setup" {
				return d.overviewPage(w, r, http.StatusBadRequest, typed, doubt)
			}
			return d.domainList(w, r, http.StatusBadRequest, typed, doubt)
		}
	}
	dom, err := ops.AddDomain(r.Context(), d.store, d.box, d.org, typed)
	if err != nil && r.PostFormValue("from") == "setup" {
		return d.overviewPage(w, r, http.StatusBadRequest, typed, errors.New(sentence(err)))
	}
	if err != nil {
		return d.domainList(w, r, http.StatusBadRequest, typed, errors.New(sentence(err)))
	}
	// The first one is a step in setting up, so back to the list of those.
	if t, err := d.store.Totals(r.Context(), d.org); err == nil && t.Domains == 1 {
		return done(w, r, "/dashboard", "")
	}
	return done(w, r, "/dashboard/domains/"+dom.ID, "")
}

// record is a DNS record as it's typed into a DNS provider's form.
type record struct {
	dns.Record
	Host, Zone string // the name, split where the provider's zone starts
	Priority   string
	State      string // checking, found, different or missing
	Now        string // what's there, if it's different
	Hint       string
}

func (d *Dashboard) records(r *http.Request, dom store.Domain, check bool) (rs []record, verified bool, zone string, servers, addresses []string) {
	ctx := r.Context()
	sending := d.sending.Get()
	seen := map[string]dns.Check{}
	all := dns.Records(dom, d.cfg.Hostname, sending)
	if check {
		var wg sync.WaitGroup
		wg.Go(func() { zone, servers = d.dns.Zone(ctx, dom.Name) })
		wg.Go(func() { addresses, _ = d.dns.LookupHost(ctx, d.cfg.Hostname) })
		var checks []dns.Check
		wg.Go(func() { checks, verified = dns.CheckAll(ctx, d.dns, dom, d.cfg.Hostname, sending) })
		wg.Wait()
		if wrong, known := dns.Wrong(checks); known && dom.VerifiedAt != nil && wrong != dom.RecordsWrong {
			if err := d.store.SetRecordsWrong(ctx, dom.ID, wrong); err != nil {
				d.log.Error("saving what a domain's records are like", "err", err)
			}
		}
		for _, c := range checks {
			seen[c.Type+c.Name] = c
		}
	}
	for _, rec := range all {
		out := record{Record: rec, Host: rec.Name, State: "missing"}
		switch c, checked := seen[rec.Type+rec.Name]; {
		case !checked:
			out.State = "checking"
		case c.OK:
			out.State = "found"
		case c.Found != "":
			out.State, out.Now = "different", c.Found
		}
		if zone != "" {
			out.Host, out.Zone = strings.TrimSuffix(strings.TrimSuffix(rec.Name, zone), "."), zone
			if out.Host == "" {
				out.Host = "@"
			}
		}
		// The heading says what a record does. Advice goes with the value.
		out.Why, out.Hint, _ = strings.Cut(rec.Why, ". ")
		if out.Hint != "" {
			out.Hint += "."
		}
		if sending.Enabled() && relay.ServiceID(sending) == "other" && strings.HasPrefix(rec.Value, "v=spf1") {
			out.Hint += " Add your sending service's own include too: this one only covers this server."
		}
		if rec.Type == "MX" {
			out.Priority, out.Value, _ = strings.Cut(rec.Value, " ")
		}
		rs = append(rs, out)
	}
	return rs, verified, zone, servers, addresses
}

func (d *Dashboard) domain(w http.ResponseWriter, r *http.Request) error {
	dom, err := d.store.DomainInOrg(r.Context(), d.org, r.PathValue("id"))
	if err != nil {
		return err
	}
	return d.domainPage(w, r, http.StatusOK, dom, connecting{})
}

// connecting is how adding a domain's records went, if that was just tried.
type connecting struct {
	Problem string
	Result  *ops.Connected
}

func (d *Dashboard) domainPage(w http.ResponseWriter, r *http.Request, status int, dom store.Domain, now connecting) error {
	// The page comes at once, and its script then asks for the checks, which can take a few seconds.
	rs, _, zone, servers, addresses := d.records(r, dom, r.URL.Query().Has("check"))
	agents, err := d.store.AgentRows(r.Context(), d.org)
	if err != nil {
		return err
	}
	on := 0
	for _, a := range agents {
		if a.DomainID == dom.ID {
			on++
		}
	}
	data := d.domainData(dom, rs, r.URL.Query().Has("check"), zone, servers, addresses, on, len(agents) == 0)
	if data["Registered"], err = ops.Registered(r.Context(), d.store, d.sending.Get(), dom); err != nil {
		return err
	}
	data["Connecting"] = now
	if r.URL.Query().Has("check") {
		pointing(data, addresses, d.publicAddress(r.Context()))
	}
	if dom.VerifiedAt == nil || dom.RecordsWrong > 0 {
		if z, h, ok := d.hostOf(r.Context(), dom.Name); ok {
			data["Host"], data["HostZone"] = h, z
		}
	}
	return d.render(w, r, status, "domain", view{Nav: "domains", Title: dom.Name, D: data})
}

// hostOf is the DNS provider that can be asked to change a domain's records, unless finding out takes long.
func (d *Dashboard) hostOf(ctx context.Context, domain string) (string, dns.Host, bool) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	zone, servers := d.dns.Zone(ctx, domain)
	h, ok := dns.HostOf(servers)
	return zone, h, ok
}

func (d *Dashboard) domainData(dom store.Domain, rs []record, checked bool, zone string, servers, addresses []string, agents int, settingUp bool) map[string]any {
	provider, link := dns.Provider(servers)
	missing := 0
	for _, r := range rs {
		if r.State == "missing" || r.State == "different" {
			missing++
		}
	}
	return map[string]any{
		"Domain": dom, "Records": rs, "Checked": checked, "Missing": missing, "Zone": zone, "Provider": provider, "ProviderLink": link, "Addresses": addresses,
		"Agents": agents, "SettingUp": settingUp, "Sending": d.sending.Get().Enabled(), "Service": serviceFor(d.sending.Get()), "SES": d.sending.Get().IsSES(), "Region": relay.SESRegion(d.sending.Get().Host), "CanRegister": relay.CanRegister(d.sending.Get()), "Sandbox": d.cfg.Sandbox,
	}
}

// publicAddress is where the internet sees this server, or empty if that can't be found out. It's looked up now and then.
func (d *Dashboard) publicAddress(ctx context.Context) string {
	if d.cfg.Sandbox {
		return ""
	}
	d.here.Lock()
	defer d.here.Unlock()
	if time.Since(d.here.at) > 10*time.Minute {
		ip, ok := ops.PublicAddress(ctx, d.Web)
		d.here.at, d.here.ip = time.Now(), ""
		if ok {
			d.here.ip = ip.String()
		}
	}
	return d.here.ip
}

// pointing says whether the server's name points here, as far as is known.
func pointing(data map[string]any, addresses []string, here string) {
	data["Here"], data["PointsHere"] = here, here != "" && slices.Contains(addresses, here)
}

func (d *Dashboard) domainRecords(w http.ResponseWriter, r *http.Request) error {
	dom, err := d.store.DomainInOrg(r.Context(), d.org, r.PathValue("id"))
	if err != nil {
		return err
	}
	rs, verified, zone, servers, addresses := d.records(r, dom, true)
	if r.Context().Err() != nil {
		return nil
	}
	if verified && dom.VerifiedAt == nil {
		if err := d.store.MarkVerified(r.Context(), dom.ID); errors.Is(err, store.ErrVerifiedByOther) {
			w.Header().Set("X-Problem", "Another account on this server verified this domain.")
		} else if err != nil {
			return err
		} else {
			// The rest of the page has changed too.
			w.Header().Set("X-Reload", "1")
		}
	}
	data := d.domainData(dom, rs, true, zone, servers, addresses, 0, false)
	pointing(data, addresses, d.publicAddress(r.Context()))
	return d.render(w, r, http.StatusOK, "domain", view{D: data})
}

// zoneFile is the records as a file most DNS providers can import.
func (d *Dashboard) zoneFile(w http.ResponseWriter, r *http.Request) error {
	dom, err := d.store.DomainInOrg(r.Context(), d.org, r.PathValue("id"))
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", dom.Name+".zone.txt"))
	for _, rec := range dns.Records(dom, d.cfg.Hostname, d.sending.Get()) {
		value := rec.Value + "."
		if rec.Type == "TXT" {
			// A string in a DNS record holds 255 bytes, and a long value is several.
			var parts []string
			for v := rec.Value; v != ""; {
				n := min(len(v), 255)
				parts, v = append(parts, `"`+v[:n]+`"`), v[n:]
			}
			value = strings.Join(parts, " ")
		}
		fmt.Fprintf(w, "%s.\t300\tIN\t%s\t%s\n", rec.Name, rec.Type, value)
	}
	return nil
}

// connectDomain adds the domain's records at its DNS provider, with a token that's used for this and not kept.
func (d *Dashboard) connectDomain(w http.ResponseWriter, r *http.Request) error {
	dom, err := d.store.DomainInOrg(r.Context(), d.org, r.PathValue("id"))
	if err != nil {
		return err
	}
	c, err := ops.Connect(r.Context(), d.Web, d.store, d.dns, d.cfg.Hostname, d.sending.Get(), dom, strings.TrimSpace(r.PostFormValue("token")), strings.TrimSpace(r.PostFormValue("secret")))
	if err != nil {
		return d.domainPage(w, r, http.StatusBadRequest, dom, connecting{Problem: sentence(err)})
	}
	if !c.OK() {
		return d.domainPage(w, r, http.StatusOK, dom, connecting{Result: &c})
	}
	return done(w, r, "/dashboard/domains/"+dom.ID, "records-added")
}

func (d *Dashboard) deleteDomain(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")
	if !store.IsID(id) {
		return store.ErrNotFound
	}
	if err := d.store.DeleteDomain(r.Context(), d.org, id); errors.Is(err, store.ErrDomainInUse) {
		return d.domainList(w, r, http.StatusConflict, "", errors.New("This domain has agents, so it can't be removed."))
	} else if err != nil {
		return err
	}
	return done(w, r, "/dashboard/domains", "domain-deleted")
}

// --- sending

type sendingForm struct {
	Provider, Region, Host, User, TLS string
	Port                              int
	HasPass                           bool
	Kept                              string // a password that was typed but not saved yet, sealed
	Checks                            []check

	TestProblem, TestFrom, TestTo string
}

func (d *Dashboard) sendingPage(w http.ResponseWriter, r *http.Request) error {
	now := d.sending.Get()
	f := sendingForm{Provider: relay.ServiceID(now), Region: relay.SESRegion(now.Host), Host: now.Host, User: now.User, TLS: now.TLS, Port: now.Port, HasPass: now.Pass != ""}
	return d.renderSending(w, r, http.StatusOK, f, "", "", false)
}

func (d *Dashboard) renderSending(w http.ResponseWriter, r *http.Request, status int, f sendingForm, problem, detail string, offerForce bool) error {
	now := d.sending.Get()
	agents, err := d.store.AgentRows(r.Context(), d.org)
	if err != nil {
		return err
	}
	t, err := d.store.Totals(r.Context(), d.org)
	if err != nil {
		return err
	}
	if f.Port == 0 {
		f.Port = 587
	}
	if f.TLS == "" {
		f.TLS = "starttls"
	}
	if f.Checks == nil {
		for _, s := range outbound.DirectChecks {
			f.Checks = append(f.Checks, check{Step: s})
		}
	}
	var blocked any
	if p, ok := d.directProblem(r.Context()); ok {
		blocked = p
	}
	return d.render(w, r, status, "sending", view{Nav: "sending", Title: "Sending", D: map[string]any{
		"HasDomain": t.Domains > 0, "On": now.Enabled(), "Now": now, "FromEnv": d.sending.FromEnv(), "Form": f, "Providers": relay.Services, "Regions": relay.SESRegions, "Agents": agents,
		"Problem": problem, "Detail": detail, "OfferForce": offerForce, "Blocked": blocked, "Editing": status != http.StatusOK && f.TestProblem == "" || r.URL.Query().Has("edit") || !now.Enabled(), "Host": d.cfg.Hostname, "Name": relay.ServiceName(now),
	}})
}

// directProblem is what's in the way of this server delivering mail itself, when that's how mail goes out and the last
// look found something.
func (d *Dashboard) directProblem(ctx context.Context) (ops.Step, bool) {
	if !d.sending.Get().Direct {
		return ops.Step{}, false
	}
	last, err := ops.LastDirect(ctx, d.store)
	if err != nil {
		d.log.Error("reading whether this server can deliver mail itself", "err", err)
		return ops.Step{}, false
	}
	return last.Problem()
}

// serviceFor is the sending service's name, when it's one that has to be told about each domain too.
func serviceFor(r config.Relay) string {
	if r.Enabled() && relay.ServiceID(r) != "other" && !r.Direct {
		return relay.ServiceName(r)
	}
	return ""
}

func (d *Dashboard) saveSending(w http.ResponseWriter, r *http.Request) error {
	now := d.sending.Get()
	if r.PostFormValue("off") != "" {
		if err := d.sending.Save(r.Context(), config.Relay{}); err != nil {
			return err
		}
		return done(w, r, "/dashboard/sending", "sending-off")
	}
	if r.PostFormValue("provider") == "direct" {
		return d.saveDirect(w, r)
	}
	f := sendingForm{Provider: r.PostFormValue("provider"), Region: r.PostFormValue("region"), Host: strings.ToLower(strings.TrimSpace(r.PostFormValue("host"))), User: strings.TrimSpace(r.PostFormValue("user")), TLS: r.PostFormValue("tls")}
	f.Port, _ = strconv.Atoi(r.PostFormValue("port"))
	if f.Provider != "other" {
		f.Port, f.TLS = 587, "starttls"
	}
	for _, p := range relay.Services {
		if p.ID == f.Provider && p.Host != "" {
			f.Host = p.Host
			if p.User != "" {
				f.User = p.User
			}
		}
	}
	if f.Provider == "ses" {
		f.Host = "email-smtp." + f.Region + ".amazonaws.com"
	}
	next := config.Relay{Host: f.Host, Port: f.Port, User: f.User, Pass: strings.TrimSpace(r.PostFormValue("pass")), TLS: f.TLS}
	// Left blank, the password stays as it was, but only for the same service, reached the same way: never sent somewhere
	// new, or without the encryption it had.
	if next.Pass == "" && now.Host == next.Host && now.Port == next.Port && now.TLS == next.TLS && now.User == next.User {
		next.Pass = now.Pass
		f.HasPass = next.Pass != ""
	}
	// One that was typed but didn't work out comes back sealed, so it needn't be found again. It's held to the same.
	sealedFor := fmt.Sprintf("a password typed for %s port %d with %s", next.Host, next.Port, next.TLS)
	if kept, err := base64.StdEncoding.DecodeString(r.PostFormValue("kept")); err == nil && next.Pass == "" && len(kept) > 0 {
		if plain, err := d.box.Open(kept, sealedFor); err == nil {
			next.Pass = string(plain)
		}
	}
	if next.Pass != "" && !f.HasPass {
		f.HasPass, f.Kept = true, base64.StdEncoding.EncodeToString(d.box.Seal([]byte(next.Pass), sealedFor))
	}
	problem := ""
	switch {
	case d.sending.FromEnv():
		problem = "Sending is set by environment variables. Change it there."
	case f.Provider == "ses" && !slices.Contains(relay.SESRegions, f.Region):
		problem = "Choose an AWS region."
	case next.Host == "" || strings.ContainsAny(next.Host, "/: "):
		problem = "Enter a server, like smtp.example.com."
	case next.Port < 1 || next.Port > 65535:
		problem = "Enter a port, usually 587."
	case next.TLS != "starttls" && next.TLS != "tls" && next.TLS != "none":
		problem = "Choose an encryption type."
	case next.User != "" && next.Pass == "":
		problem = "Enter the password. A saved one is only used with the same server, port, encryption and username."
	}
	if problem != "" {
		return d.renderSending(w, r, http.StatusBadRequest, f, problem, "", false)
	}
	force := r.PostFormValue("force") != ""
	if !force {
		if err := outbound.Check(r.Context(), d.cfg.Hostname, next); err != nil {
			return d.renderSending(w, r, http.StatusBadRequest, f, outbound.Explain(err), err.Error(), true)
		}
	}
	if err := d.sending.Save(r.Context(), next); err != nil {
		return err
	}
	if force {
		return d.sendingSaved(w, r, "sending-forced")
	}
	return d.sendingSaved(w, r, "sending-saved")
}

func (d *Dashboard) sendingSaved(w http.ResponseWriter, r *http.Request, note string) error {
	d.sender.Wake()
	// While setting up, there's no agent to test with yet, and more to do.
	if t, err := d.store.Totals(r.Context(), d.org); err == nil && t.Agents == 0 {
		return done(w, r, "/dashboard", "sending-saved")
	}
	return done(w, r, "/dashboard/sending", note)
}

// check is something to get right before this server can deliver mail itself, and how it went.
type check struct {
	outbound.Step
	State        string // empty, passed or failed
	Text, Detail string
}

// passed is when each check last passed. The page does them one by one as they're watched, and saving asks again.
type passed struct {
	sync.Mutex
	at map[string]time.Time
}

func (d *Dashboard) check(r *http.Request, s outbound.Step) check {
	if p := d.sender.CheckDirect(r.Context(), d.dns, s.ID); p != nil {
		return check{s, "failed", p.Text, p.Detail}
	}
	d.passed.Lock()
	defer d.passed.Unlock()
	if d.passed.at == nil {
		d.passed.at = map[string]time.Time{}
	}
	d.passed.at[s.ID] = time.Now()
	return check{Step: s, State: "passed"}
}

// sendingCheck does one check, for the page's script.
func (d *Dashboard) sendingCheck(w http.ResponseWriter, r *http.Request) error {
	for _, s := range outbound.DirectChecks {
		if s.ID == r.PathValue("id") {
			c := d.check(r, s)
			w.Header().Set("Content-Type", "application/json")
			return json.NewEncoder(w).Encode(map[string]string{"state": c.State, "text": c.Text, "detail": c.Detail})
		}
	}
	return store.ErrNotFound
}

// saveDirect has this server deliver mail itself, but only once every check passes.
func (d *Dashboard) saveDirect(w http.ResponseWriter, r *http.Request) error {
	f := sendingForm{Provider: "direct"}
	if d.sending.FromEnv() {
		return d.renderSending(w, r, http.StatusBadRequest, f, "Sending is set by environment variables. Change it there.", "", false)
	}
	f.Checks = make([]check, len(outbound.DirectChecks))
	var wg sync.WaitGroup
	for i, s := range outbound.DirectChecks {
		d.passed.Lock()
		recent := time.Since(d.passed.at[s.ID]) < time.Minute
		d.passed.Unlock()
		if recent {
			f.Checks[i] = check{Step: s, State: "passed"}
			continue
		}
		wg.Go(func() { f.Checks[i] = d.check(r, s) })
	}
	wg.Wait()
	var steps []ops.Step
	for _, c := range f.Checks {
		steps = append(steps, ops.Step{ID: c.ID, Title: c.Title, Done: c.State == "passed", Do: strings.TrimSpace(c.Text + " " + c.Detail)})
	}
	if err := ops.SaveDirect(r.Context(), d.store, steps); err != nil {
		return err
	}
	for _, c := range f.Checks {
		if c.State != "passed" {
			return d.renderSending(w, r, http.StatusBadRequest, f, "", "", false)
		}
	}
	if err := d.sending.Save(r.Context(), config.Relay{Direct: true}); err != nil {
		return err
	}
	return d.sendingSaved(w, r, "sending-saved")
}

func (d *Dashboard) sendTest(w http.ResponseWriter, r *http.Request) error {
	ag, err := d.store.AgentInOrg(r.Context(), d.org, r.PostFormValue("agent"))
	if err != nil {
		return err
	}
	m, err := d.api.Send(r.Context(), ag, r.PostFormValue("to"), "A test from CopyRoom", "Sending works from "+ag.Address+".\n\nReply to test receiving.")
	if err != nil {
		msg, known := explained(err)
		if !known {
			return err
		}
		now := d.sending.Get()
		return d.renderSending(w, r, http.StatusBadRequest, sendingForm{Provider: relay.ServiceID(now), TestProblem: msg, TestFrom: ag.ID, TestTo: r.PostFormValue("to")}, "", "", false)
	}
	return done(w, r, "/dashboard/emails/"+m.ID, "")
}

// explained is an error from the API in the words of a form, which has labels and not field names.
func explained(err error) (string, bool) {
	msg, known := api.Explain(err)
	for field, label := range map[string]string{"url ": "The URL ", "name ": "The address ", "display_name ": "The display name "} {
		if rest, ok := strings.CutPrefix(msg, field); ok {
			return label + rest, known
		}
	}
	return msg, known
}

func sentence(err error) string {
	s := err.Error()
	if msg, known := explained(err); known {
		return msg
	}
	if s == "" {
		return s
	}
	// A domain keeps its small letters.
	if first, _, _ := strings.Cut(s, " "); !strings.Contains(first, ".") {
		s = strings.ToUpper(s[:1]) + s[1:]
	}
	return s + "."
}
