package main

import (
	"context"
	"errors"

	"github.com/dandan002/copyroom/internal/relay"
	"github.com/dandan002/copyroom/internal/ui"
)

// asks is what to ask for when a command is run without its one argument, by someone who's there to answer.
var asks = map[string]func(*admin, context.Context) (string, error){
	"domain add": func(a *admin, ctx context.Context) (string, error) {
		return a.Line(ctx, "Domain", "such as agents.example.com")
	},
	"domain check":     (*admin).askDomain,
	"domain connect":   (*admin).askDomain,
	"token create":     (*admin).askDomain,
	"sending set":      (*admin).askService,
	"agent suspend":    (*admin).askAgent,
	"agent resume":     (*admin).askAgent,
	"agent rotate-key": (*admin).askAgent,
	"webhook list":     (*admin).askAgent,
}

func (a *admin) askDomain(ctx context.Context) (string, error) {
	ds, err := a.store.Domains(ctx, a.org)
	if err != nil {
		return "", err
	}
	if len(ds) == 0 {
		return "", errors.New("there are no domains yet; run: copyroom domain add")
	}
	var cs []ui.Choice
	for _, d := range ds {
		about := "verified"
		if d.VerifiedAt == nil {
			about = "not verified yet"
		}
		cs = append(cs, ui.Choice{Name: d.Name, About: about})
	}
	i, err := a.Choose(ctx, "Which domain?", cs)
	return cs[i].Name, err
}

func (a *admin) askAgent(ctx context.Context) (string, error) {
	as, err := a.store.Agents(ctx, a.org)
	if err != nil {
		return "", err
	}
	if len(as) == 0 {
		return "", errors.New("there are no agents yet")
	}
	var cs []ui.Choice
	for _, ag := range as {
		about := ""
		if ag.SuspendedAt != nil {
			about = "suspended"
		}
		cs = append(cs, ui.Choice{Name: ag.Address, About: about})
	}
	i, err := a.Choose(ctx, "Which agent?", cs)
	return cs[i].Name, err
}

func (a *admin) askService(ctx context.Context) (string, error) {
	if a.sending.FromEnv() {
		return "", relay.ErrFromEnv
	}
	var cs []ui.Choice
	for _, s := range relay.Services {
		about := s.Hint
		switch s.ID {
		case "other":
			about = "Any server that takes SMTP"
		case "direct":
			about = "No service. Needs outgoing port 25 and reverse DNS"
		}
		cs = append(cs, ui.Choice{Name: s.Name, About: about})
	}
	i, err := a.Choose(ctx, "How should mail go out?", cs)
	return relay.Services[i].ID, err
}

// askOptions asks for what a service needs and wasn't given.
func (a *admin) askOptions(ctx context.Context, id string) error {
	o := &a.options
	if id == "ses" && o.Region == "" {
		var cs []ui.Choice
		for _, r := range relay.SESRegions {
			cs = append(cs, ui.Choice{Name: r})
		}
		i, err := a.Choose(ctx, "AWS region", cs)
		if err != nil {
			return err
		}
		o.Region = cs[i].Name
	}
	var err error
	if id == "other" && o.Host == "" {
		if o.Host, err = a.Line(ctx, "Server", "such as smtp.example.com"); err != nil {
			return err
		}
	}
	if o.User == "" && (id == "ses" || id == "mailgun" || id == "other") {
		if o.User, err = a.Line(ctx, "Username", ""); err != nil {
			return err
		}
	}
	return nil
}

// passwordName is what a service calls the thing it wants as a password.
func passwordName(id string, awsSecret bool) string {
	switch {
	case id == "resend" || id == "sendgrid":
		return "API key"
	case id == "postmark":
		return "Server API token"
	case id == "ses" && awsSecret:
		return "Secret access key"
	}
	return "Password"
}
