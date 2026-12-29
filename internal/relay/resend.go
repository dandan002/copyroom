package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/net/publicsuffix"

	"github.com/dandan002/copyroom/internal/config"
	"github.com/dandan002/copyroom/internal/dns"
)

// CanRegister is whether domains can be added at this sending service with the key that sends.
func CanRegister(r config.Relay) bool { return ServiceID(r) == "resend" && r.Pass != "" }

// ErrSendOnly is a key that can send, and nothing else.
var ErrSendOnly = errors.New("Resend's API key can only send, so it can't add the domain there")

const resendAPI = "https://api.resend.com/domains"

type resendDomain struct {
	ID, Name     string
	Capabilities struct{ Receiving string }
	Records      []struct {
		Record, Type, Name, Value, Status string
		Priority                          int
	}
}

// Registered is a domain at the sending service.
type Registered struct {
	// Records are those it wants.
	Records []dns.Record
	// Verified is whether it has found them all.
	Verified bool
	// Verify has it look for them.
	Verify func(context.Context) error
}

// Register adds a domain at the sending service, unless it's there. With receive, the service also takes in the
// domain's mail.
func Register(ctx context.Context, client *http.Client, r config.Relay, domain string, receive bool) (Registered, error) {
	call := func(ctx context.Context, method, address string, body, into any) error {
		return resend(ctx, client, r.Pass, method, address, body, into)
	}
	var d resendDomain
	for after := ""; d.ID == ""; {
		var page struct {
			HasMore bool `json:"has_more"`
			Data    []resendDomain
		}
		if err := call(ctx, "GET", resendAPI+"?limit=100"+after, nil, &page); err != nil {
			return Registered{}, err
		}
		for _, have := range page.Data {
			if strings.EqualFold(have.Name, domain) {
				d.ID = have.ID
			}
		}
		if !page.HasMore || len(page.Data) == 0 {
			break
		}
		after = "&after=" + url.QueryEscape(page.Data[len(page.Data)-1].ID)
	}
	both := map[string]string{"sending": "enabled", "receiving": "enabled"}
	var err error
	if d.ID == "" {
		add := map[string]any{"name": domain}
		if receive {
			add["capabilities"] = both
		}
		err = call(ctx, "POST", resendAPI, add, &d)
	} else {
		at := resendAPI + "/" + url.PathEscape(d.ID)
		if err = call(ctx, "GET", at, nil, &d); err == nil && receive && d.Capabilities.Receiving != "enabled" {
			if err = call(ctx, "PATCH", at, map[string]any{"capabilities": both}, nil); err == nil {
				id := d.ID
				d = resendDomain{ID: id}
				err = call(ctx, "GET", at, nil, &d)
			}
		}
	}
	if err != nil {
		return Registered{}, err
	}
	out := Registered{Verified: len(d.Records) > 0, Verify: func(ctx context.Context) error {
		return call(ctx, "POST", resendAPI+"/"+url.PathEscape(d.ID)+"/verify", nil, nil)
	}}
	for _, rec := range d.Records {
		if rec.Value == "" || rec.Type != "MX" && rec.Type != "TXT" && rec.Type != "CNAME" {
			continue
		}
		out.Verified = out.Verified && rec.Status == "verified"
		one := dns.Record{Type: rec.Type, Name: resendName(rec.Name, domain), Value: strings.Trim(strings.TrimSuffix(rec.Value, "."), `"`), Why: "lets Resend send for the domain"}
		if rec.Type == "MX" {
			one.Value = fmt.Sprintf("%d %s", rec.Priority, one.Value)
			if one.Name == domain {
				one.Why = "receives mail"
			}
		}
		out.Records = append(out.Records, one)
	}
	return out, nil
}

// resendName is a record's whole name. Resend leaves off the registered domain: for agents.acme.com it says send.agents.
func resendName(name, domain string) string {
	name = strings.TrimSuffix(name, ".")
	if name == "" || name == "@" {
		return domain
	}
	if name == domain || strings.HasSuffix(name, "."+domain) {
		return name
	}
	if root, err := publicsuffix.EffectiveTLDPlusOne(domain); err == nil && root != domain {
		sub := strings.TrimSuffix(domain, "."+root)
		if name == sub || strings.HasSuffix(name, "."+sub) {
			return name + "." + root
		}
	}
	return name + "." + domain
}

func resend(ctx context.Context, client *http.Client, key, method, address string, body, into any) error {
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
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("User-Agent", "CopyRoom")
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("couldn't reach Resend: %w", err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 128<<20))
	if err != nil {
		return fmt.Errorf("couldn't reach Resend: %w", err)
	}
	if res.StatusCode/100 != 2 {
		var no struct{ Name, Message string }
		json.Unmarshal(raw, &no)
		if no.Name == "restricted_api_key" && res.StatusCode == 401 {
			return ErrSendOnly
		}
		if no.Message == "" {
			no.Message = res.Status
		}
		return fmt.Errorf("Resend said: %s", no.Message)
	}
	if into == nil {
		return nil
	}
	return json.Unmarshal(raw, into)
}
