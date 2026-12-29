package relay

import (
	"cmp"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"slices"
	"strings"

	"github.com/dandan002/copyroom/internal/config"
)

// Service is a sending service people can choose by name.
type Service struct {
	ID, Name, Host, User, Hint, Link string
	Port                             int
}

var Services = []Service{
	{ID: "direct", Name: "This server"},
	{ID: "ses", Name: "Amazon SES", Port: 587, Link: "https://console.aws.amazon.com/ses/home#/smtp", Hint: "Use SMTP credentials, not AWS access keys."},
	{ID: "resend", Name: "Resend", Host: "smtp.resend.com", User: "resend", Port: 587, Link: "https://resend.com/api-keys", Hint: "Create an API key with Sending access."},
	{ID: "postmark", Name: "Postmark", Host: "smtp.postmarkapp.com", Port: 587, Link: "https://account.postmarkapp.com/servers", Hint: "Use your server API token for both."},
	{ID: "sendgrid", Name: "SendGrid", Host: "smtp.sendgrid.net", User: "apikey", Port: 587, Link: "https://app.sendgrid.com/settings/api_keys", Hint: "Needs Mail Send access."},
	{ID: "mailgun", Name: "Mailgun", Host: "smtp.mailgun.org", Port: 587, Link: "https://app.mailgun.com", Hint: "Use your sending domain's SMTP credentials."},
	{ID: "other", Name: "Other SMTP", Port: 587},
}

// SESRegions are where Amazon SES has SMTP servers.
var SESRegions = []string{"us-east-1", "us-east-2", "us-west-1", "us-west-2", "ca-central-1", "eu-west-1", "eu-west-2", "eu-west-3", "eu-central-1", "eu-north-1", "eu-south-1", "ap-south-1", "ap-southeast-1", "ap-southeast-2", "ap-northeast-1", "ap-northeast-2", "ap-northeast-3", "sa-east-1", "me-south-1", "af-south-1", "il-central-1"}

// SESRegion is the AWS region of an SES server, or nothing if it isn't one.
func SESRegion(host string) string {
	region, ok := strings.CutPrefix(strings.SplitN(host, ".amazonaws.com", 2)[0], "email-smtp.")
	if !ok {
		return ""
	}
	return region
}

// ServiceID is which of Services these settings are for. The server itself is suggested when there are none.
func ServiceID(r config.Relay) string {
	switch {
	case r.Direct || !r.Enabled():
		return "direct"
	case r.IsSES():
		return "ses"
	}
	for _, s := range Services {
		if s.Host != "" && s.Host == r.Host {
			return s.ID
		}
	}
	return "other"
}

func ServiceName(r config.Relay) string {
	id := ServiceID(r)
	for _, s := range Services {
		if s.ID == id && id != "other" {
			return s.Name
		}
	}
	return r.Host
}

// Options are what else is known about a service. Only those it needs are used.
type Options struct {
	Region, Host, User, Pass, TLS string
	Port                          int
	// AWSSecret is whether Pass is the secret of an IAM access key, which SES's password is made from.
	AWSSecret bool
}

// For is the settings for one of Services by its ID, without checking that they work.
func For(id string, o Options) (config.Relay, error) {
	i := slices.IndexFunc(Services, func(s Service) bool { return s.ID == id })
	if i < 0 {
		var ids []string
		for _, s := range Services {
			ids = append(ids, s.ID)
		}
		return config.Relay{}, fmt.Errorf("there's no service called %q; use one of %s", id, strings.Join(ids, ", "))
	}
	s := Services[i]
	if id == "direct" {
		return config.Relay{Direct: true}, nil
	}
	r := config.Relay{Host: cmp.Or(s.Host, strings.ToLower(o.Host)), Port: cmp.Or(o.Port, s.Port), User: cmp.Or(s.User, o.User), Pass: o.Pass, TLS: cmp.Or(o.TLS, "starttls")}
	switch {
	case id == "ses" && !slices.Contains(SESRegions, o.Region):
		return r, fmt.Errorf("say which AWS region with --region, one of %s", strings.Join(SESRegions, ", "))
	case id == "ses":
		r.Host = "email-smtp." + o.Region + ".amazonaws.com"
	case id == "postmark":
		r.User = cmp.Or(o.User, o.Pass)
	}
	if o.AWSSecret && id != "ses" {
		return r, fmt.Errorf("--aws-secret is only for ses")
	}
	if o.AWSSecret {
		r.Pass = sesPassword(o.Pass, o.Region)
	}
	switch {
	case r.Host == "" || strings.ContainsAny(r.Host, "/: "):
		return r, fmt.Errorf("say which server with --host, like smtp.example.com")
	case r.Port < 1 || r.Port > 65535:
		return r, fmt.Errorf("%d isn't a port", r.Port)
	case r.TLS != "starttls" && r.TLS != "tls" && r.TLS != "none":
		return r, fmt.Errorf("--tls must be starttls, tls or none, not %q", r.TLS)
	case r.User == "" && id != "other":
		return r, fmt.Errorf("say which username with --user")
	case r.User != "" && r.Pass == "":
		return r, fmt.Errorf("the password is empty")
	}
	return r, nil
}

// sesPassword makes an SMTP password from an IAM secret access key, the way AWS documents:
// https://docs.aws.amazon.com/ses/latest/dg/smtp-credentials.html
func sesPassword(secret, region string) string {
	key := []byte("AWS4" + secret)
	for _, part := range []string{"11111111", region, "ses", "aws4_request", "SendRawEmail"} {
		h := hmac.New(sha256.New, key)
		h.Write([]byte(part))
		key = h.Sum(nil)
	}
	return base64.StdEncoding.EncodeToString(append([]byte{4}, key...))
}
