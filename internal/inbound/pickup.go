package inbound

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"blitiri.com.ar/go/spf"

	"github.com/dandan002/copyroom/internal/config"
	"github.com/dandan002/copyroom/internal/message"
	"github.com/dandan002/copyroom/internal/relay"
	"github.com/dandan002/copyroom/internal/store"
)

const (
	lookEvery = 5 * time.Second
	// How far back to look past the newest email seen, for any that show up out of order.
	overlap = time.Hour
	// Mail an agent has no room for, or that can't be fetched, is tried again for as long as other mail servers would.
	giveUpAfter = 5 * 24 * time.Hour
)

// Pickup receives mail for a computer the internet can't reach, by asking Resend for what has come. Mail that comes
// while this computer is asleep or offline waits there.
type Pickup struct {
	cfg      config.Config
	store    *store.Store
	sending  func() config.Relay
	web      *http.Client
	resolver spf.DNSResolver
	log      *slog.Logger

	problem  string // as last saved
	settled  map[string]string
	nextLook map[string]time.Time
	verified map[string]time.Time // when Resend was last asked to look for a domain's records
}

func NewPickup(cfg config.Config, st *store.Store, sending func() config.Relay, web *http.Client, resolver spf.DNSResolver, log *slog.Logger) *Pickup {
	return &Pickup{cfg: cfg, store: st, sending: sending, web: web, resolver: ownKeys{resolver, st}, log: log,
		problem: "?", settled: map[string]string{}, nextLook: map[string]time.Time{}, verified: map[string]time.Time{}}
}

// Run looks for mail until ctx ends.
func (p *Pickup) Run(ctx context.Context) {
	for ctx.Err() == nil {
		p.Look(ctx)
		select {
		case <-ctx.Done():
		case <-time.After(lookEvery):
		}
	}
}

// Look sets up any domain that isn't yet, and fetches the mail that's waiting.
func (p *Pickup) Look(ctx context.Context) {
	r := p.sending()
	err := errors.New("Mail can't come in until you connect Resend, with an API key that has full access")
	if relay.CanRegister(r) {
		if err = p.domains(ctx, r); err == nil {
			err = p.fetch(ctx, r)
		} else if ferr := p.fetch(ctx, r); ferr != nil {
			err = ferr
		}
		if errors.Is(err, relay.ErrSendOnly) {
			err = errors.New("Resend's API key can only send, so mail can't come in. Connect one with full access")
		}
	}
	if ctx.Err() != nil {
		return
	}
	now := ""
	if err != nil {
		now = err.Error()
	}
	if now == p.problem {
		return
	}
	if now != "" {
		p.log.Warn("receiving mail", "err", now)
	}
	if err := p.store.SetSetting(ctx, store.ReceiveProblem, []byte(now)); err == nil {
		p.problem = now
	}
}

// domains adds each domain at Resend, notes the records it asks for, and has it look for them until it finds them.
func (p *Pickup) domains(ctx context.Context, r config.Relay) error {
	ds, err := p.store.AllDomains(ctx)
	if err != nil {
		return err
	}
	var problem error
	for _, d := range ds {
		if p.settled[d.ID] == r.Pass {
			continue
		}
		if time.Now().Before(p.nextLook[d.ID]) {
			// Still wrong, if it was.
			if len(d.ServiceRecords) == 0 && p.problem != "" && p.problem != "?" {
				problem = errors.New(p.problem)
			}
			continue
		}
		p.nextLook[d.ID] = time.Now().Add(time.Minute)
		there, err := relay.Register(ctx, p.web, r, d.Name, true)
		if err != nil {
			problem = err
			continue
		}
		var rs []store.ServiceRecord
		for _, rec := range there.Records {
			rs = append(rs, store.ServiceRecord{Type: rec.Type, Name: rec.Name, Value: rec.Value})
		}
		if !slices.Equal(rs, d.ServiceRecords) {
			if err := p.store.SetServiceRecords(ctx, d.ID, rs); err != nil {
				return err
			}
		}
		if there.Verified {
			p.settled[d.ID] = r.Pass
		} else if time.Since(p.verified[d.ID]) > 5*time.Minute {
			p.verified[d.ID] = time.Now()
			if err := there.Verify(ctx); err != nil {
				problem = err
			}
		}
	}
	return problem
}

func (p *Pickup) fetch(ctx context.Context, r config.Relay) error {
	since, err := p.store.LastPickup(ctx)
	if errors.Is(err, store.ErrNotFound) {
		// Mail from before there was a server isn't for anyone here.
		if since, err = p.started(ctx); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else {
		since = since.Add(-overlap)
	}
	waiting, err := relay.Waiting(ctx, p.web, r, since)
	if err != nil {
		return err
	}
	var new []store.Pickup
	for _, w := range waiting {
		new = append(new, store.Pickup{ID: w.ID, ArrivedAt: w.At})
	}
	if len(new) > 0 {
		if err := p.store.AddPickups(ctx, new); err != nil {
			return err
		}
	}
	due, err := p.store.DuePickups(ctx)
	if err != nil {
		return err
	}
	for _, d := range due {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := p.receive(ctx, r, d.ID)
		if err == nil || time.Since(d.ArrivedAt) > giveUpAfter && d.Tries > 5 {
			if err != nil {
				p.log.Error("gave up on an email", "resend_id", d.ID, "err", err)
			}
			if err := p.store.PickedUp(ctx, d.ID); err != nil {
				return err
			}
			continue
		}
		p.log.Warn("couldn't receive an email, and will try again", "resend_id", d.ID, "err", err)
		if err := p.store.PickUpLater(ctx, d.ID, min(time.Minute<<min(d.Tries, 6), time.Hour)); err != nil {
			return err
		}
	}
	return nil
}

// started is when mail was first looked for.
func (p *Pickup) started(ctx context.Context) (time.Time, error) {
	saved, err := p.store.Setting(ctx, "receive-since")
	if errors.Is(err, store.ErrNotFound) {
		saved = []byte(time.Now().Add(-overlap).UTC().Format(time.RFC3339))
		err = p.store.SetSetting(ctx, "receive-since", saved)
	}
	if err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339, string(saved))
}

// receive files one email for the agents it's for. An error is worth trying again.
func (p *Pickup) receive(ctx context.Context, r config.Relay, id string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	drop := func(why string) error {
		p.log.Info("left an email", "resend_id", id, "why", why)
		return nil
	}
	e, raw, err := relay.Fetch(ctx, p.web, r, id, p.cfg.MaxMessageBytes)
	if errors.Is(err, relay.ErrTooLarge) {
		return drop("it's too large")
	}
	if err != nil {
		return err
	}
	to := map[string]*delivery{}
	for _, address := range slices.Concat(e.ReceivedFor, e.To, e.Cc, e.Bcc) {
		address = strings.ToLower(strings.TrimSpace(address))
		if i := strings.LastIndex(address, "<"); i >= 0 {
			address = strings.TrimSuffix(address[i+1:], ">")
		}
		a, err := p.store.Recipient(ctx, address)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if to[a.ID] == nil {
			to[a.ID] = &delivery{agent: a}
		}
		if !slices.Contains(to[a.ID].to, address) {
			to[a.ID].to = append(to[a.ID].to, address)
		}
	}
	if len(to) == 0 {
		return drop("nobody here has its address")
	}
	if hops(raw) > maxHops {
		return drop("mail loop")
	}
	m := message.Parse(raw, "")
	if m.FromCount > 1 {
		return drop("more than one From address")
	}
	// Where it came from only Resend saw, so what it says of that is taken. Signatures are checked here too.
	v := authenticate(ctx, p.resolver, raw, nil, "", "", m)
	if a := e.Authentication; a != nil {
		if a.SPF == "pass" || a.SPF == "fail" {
			v.SPF = a.SPF
		}
		if a.DMARC == "pass" {
			v.DMARC, v.SenderVerified = "pass", m.FromCount == 1 && !m.Repeated
		}
	}
	raw = append(fmt.Appendf(nil, "Received: from Resend by %s with HTTPS id %s; %s\r\n", p.cfg.Hostname, token(id), time.Now().Format(time.RFC1123Z)), raw...)
	// One agent without room doesn't keep it from the others. Those who have it already are skipped the next time.
	var full error
	for _, d := range to {
		err := p.store.SaveInbound(ctx, []store.Inbound{{Agent: d.agent, DeliveredTo: d.to, Parsed: m, Auth: v.Auth, Raw: raw, MaxStored: p.cfg.MaxStoredBytes}})
		if errors.Is(err, store.ErrFull) {
			full = err
		} else if err != nil {
			return err
		}
	}
	if full == nil {
		p.log.Info("received mail", "agents", len(to), "bytes", len(raw), "sender_verified", v.SenderVerified)
	}
	return full
}
