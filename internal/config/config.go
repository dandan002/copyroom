// Package config reads CopyRoom's settings from the environment.
package config

import (
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	DatabaseURL string
	// Hostname is this server's public name: what MX records point at and what it says in HELO.
	Hostname string
	// BaseURL is where agents reach the HTTP API.
	BaseURL  string
	HTTPAddr string
	SMTPAddr string
	// TLSCert and TLSKey are PEM files for SMTP STARTTLS. Without them a self-signed certificate is used, which other
	// mail servers accept for opportunistic TLS.
	TLSCert, TLSKey string
	// SecretKey is 32 bytes in base64. Without it one is generated in DataDir.
	SecretKey string
	DataDir   string

	Relay Relay

	MaxMessageBytes int64
	// SendsPerHour is the most recipients an agent can send to in an hour, and SendsPerDomainHour all those on a domain.
	// SendsPerThreadHour is the most emails in a conversation. They stop a runaway agent, or two auto-repliers answering
	// each other. 0 is no limit.
	SendsPerHour       int
	SendsPerDomainHour int
	SendsPerThreadHour int
	// MaxStoredBytes is the most mail to keep for each agent, and KeepFor how long to keep it. 0 is no limit, and for ever.
	MaxStoredBytes int64
	KeepFor        time.Duration
	// AllowPrivateWebhooks lets webhooks use http and addresses on private networks, for apps running beside CopyRoom.
	AllowPrivateWebhooks bool
	// Proxy is the reverse proxy in front, as names, addresses or ranges with commas between. Only it is believed about
	// who a request is from.
	Proxy string
	// Dashboard is whether to serve the web pages for whoever runs the server.
	Dashboard bool
	// ViaResend is for a computer the internet can't reach, such as one at home: Resend receives its mail, and it's
	// fetched from there. Otherwise mail comes straight to SMTPAddr.
	ViaResend bool
	// Sandbox is for looking around on one machine. Only it runs without a public name, and no real mail comes or goes.
	Sandbox bool
}

// Relay is how mail goes out: through an SMTP service, or straight to each recipient's mail server.
type Relay struct {
	// Direct is without a service. The rest is then unused, but for SPF.
	Direct           bool
	Host, User, Pass string
	Port             int
	// TLS is "starttls" (default), "tls" or "none".
	TLS string
	// SPF overrides the SPF record suggested for a domain.
	SPF string
}

// MX is the name MX records point to, or "" if that's for Resend to say.
func (c Config) MX() string {
	if c.ViaResend {
		return ""
	}
	return c.Hostname
}

// Private is whether only this computer can reach the API, which is allowed when its mail comes in through Resend.
func (c Config) Private() bool { return loopback(c.BaseURL) }

func loopback(address string) bool {
	u, err := url.Parse(address)
	if err != nil {
		return false
	}
	ip, _ := netip.ParseAddr(u.Hostname())
	return u.Hostname() == "localhost" || ip.IsLoopback()
}

func (r Relay) Enabled() bool { return r.Direct || r.Host != "" }

// IsSES is whether the relay is Amazon SES.
func (r Relay) IsSES() bool {
	return strings.HasPrefix(r.Host, "email-smtp") && strings.Contains(r.Host, ".amazonaws.com")
}

// SESDomain is the domain of the Message-IDs SES gives what it sends, "email" standing for us-east-1.
func (r Relay) SESDomain() string {
	region := strings.TrimPrefix(strings.SplitN(r.Host, ".amazonaws.com", 2)[0], "email-smtp.")
	if region == "us-east-1" {
		region = "email"
	}
	return region + ".amazonses.com"
}

// SPFRecord is the SPF record a domain sending this way should have, from a server with this name.
func (r Relay) SPFRecord(hostname string) string {
	switch {
	case r.SPF != "":
		return r.SPF
	case r.Direct:
		return "v=spf1 a:" + hostname + " ~all"
	case r.IsSES():
		return "v=spf1 include:amazonses.com ~all"
	}
	for host, include := range map[string]string{"smtp.resend.com": "amazonses.com", "smtp.postmarkapp.com": "spf.mtasv.net", "smtp.sendgrid.net": "sendgrid.net", "smtp.mailgun.org": "mailgun.org", "smtp.eu.mailgun.org": "mailgun.org"} {
		if r.Host == host {
			return "v=spf1 include:" + include + " ~all"
		}
	}
	return "v=spf1 mx ~all"
}

// AcceptOldNames lets settings go by the names they had when this was called mailsend. The new name wins if both are set.
func AcceptOldNames() {
	for _, s := range os.Environ() {
		name, value, _ := strings.Cut(s, "=")
		if rest, old := strings.CutPrefix(name, "MAILSEND_"); old {
			if _, set := os.LookupEnv("COPYROOM_" + rest); !set {
				os.Setenv("COPYROOM_"+rest, value)
			}
		}
	}
}

var label = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// Endings that nobody on the internet can look up, and the names examples use.
var notPublic = []string{"localhost", "local", "localdomain", "internal", "intranet", "lan", "home", "corp", "home.arpa", "test", "invalid", "example", "example.com", "example.net", "example.org"}

// PublicName is what's wrong with a name for a server that the internet has to find, or nil.
func PublicName(name string) error {
	const like = "This server's own domain name is needed, such as mail.acme.com"
	if name == "" {
		return fmt.Errorf("COPYROOM_HOSTNAME is not set. %s", like)
	}
	if _, err := netip.ParseAddr(name); err == nil {
		return fmt.Errorf("COPYROOM_HOSTNAME can't be an IP address, because mail is only sent to names. %s", like)
	}
	if slices.ContainsFunc(notPublic, func(end string) bool { return name == end || strings.HasSuffix(name, "."+end) }) {
		return fmt.Errorf("COPYROOM_HOSTNAME is %s, which nobody else can reach. %s", name, like)
	}
	labels := strings.Split(name, ".")
	if len(labels) < 2 || len(name) > 253 || slices.ContainsFunc(labels, func(l string) bool { return !label.MatchString(l) }) {
		return fmt.Errorf("COPYROOM_HOSTNAME is %q, which isn't a domain name. %s", name, like)
	}
	return nil
}

func FromEnv() (Config, error) {
	c := Config{
		DatabaseURL: os.Getenv("COPYROOM_DATABASE_URL"),
		Hostname:    strings.TrimSuffix(strings.ToLower(env("COPYROOM_HOSTNAME", "")), "."),
		HTTPAddr:    env("COPYROOM_HTTP_ADDR", ":8080"),
		SMTPAddr:    env("COPYROOM_SMTP_ADDR", ":2525"),
		TLSCert:     os.Getenv("COPYROOM_TLS_CERT"),
		TLSKey:      os.Getenv("COPYROOM_TLS_KEY"),
		SecretKey:   os.Getenv("COPYROOM_SECRET_KEY"),
		DataDir:     env("COPYROOM_DATA_DIR", "./data"),
		Proxy:       os.Getenv("COPYROOM_PROXY"),
		Relay: Relay{
			Host: os.Getenv("COPYROOM_RELAY_HOST"),
			User: os.Getenv("COPYROOM_RELAY_USER"),
			Pass: os.Getenv("COPYROOM_RELAY_PASS"),
			TLS:  env("COPYROOM_RELAY_TLS", "starttls"),
			SPF:  os.Getenv("COPYROOM_SPF"),
		},
	}
	if c.DatabaseURL == "" {
		return c, fmt.Errorf("COPYROOM_DATABASE_URL is not set")
	}
	for _, b := range []struct {
		name, def string
		to        *bool
	}{
		{"COPYROOM_ALLOW_PRIVATE_WEBHOOKS", "false", &c.AllowPrivateWebhooks},
		{"COPYROOM_DASHBOARD", "true", &c.Dashboard},
		{"COPYROOM_SEND_DIRECT", "false", &c.Relay.Direct},
		{"COPYROOM_SANDBOX", "false", &c.Sandbox},
	} {
		v, err := strconv.ParseBool(env(b.name, b.def))
		if err != nil {
			return c, fmt.Errorf("%s must be true or false", b.name)
		}
		*b.to = v
	}
	if c.Relay.Direct && c.Relay.Host != "" {
		return c, fmt.Errorf("COPYROOM_SEND_DIRECT sends without a service, so COPYROOM_RELAY_HOST can't be set too")
	}
	switch v := env("COPYROOM_RECEIVE", "here"); v {
	case "here":
	case "resend":
		c.ViaResend = !c.Sandbox
	default:
		return c, fmt.Errorf("COPYROOM_RECEIVE must be here or resend, not %q", v)
	}
	if c.Relay.Direct && c.ViaResend {
		return c, fmt.Errorf("COPYROOM_SEND_DIRECT needs a server the internet can reach, and COPYROOM_RECEIVE=resend is for one it can't")
	}
	if c.Relay.Direct && c.Sandbox {
		return c, fmt.Errorf("COPYROOM_SEND_DIRECT sends real mail, which the sandbox doesn't")
	}
	if c.Sandbox {
		c.Hostname = "localhost"
	} else if err := PublicName(c.Hostname); err != nil {
		return c, err
	}
	c.BaseURL = strings.TrimRight(env("COPYROOM_BASE_URL", "https://"+c.Hostname), "/")
	if u, err := url.Parse(c.BaseURL); err != nil || u.Hostname() == "" {
		return c, fmt.Errorf("COPYROOM_BASE_URL must be a whole address, such as https://mail.acme.com")
	} else if c.Private() && !c.Sandbox && !c.ViaResend {
		return c, fmt.Errorf("COPYROOM_BASE_URL is %s, which only this machine can reach. Leave it out to use https://%s", c.BaseURL, c.Hostname)
	}
	switch c.Relay.TLS {
	case "starttls", "tls", "none":
	default:
		return c, fmt.Errorf("COPYROOM_RELAY_TLS must be starttls, tls or none, not %q", c.Relay.TLS)
	}
	var maxMB, storageMB, keepDays int
	for _, n := range []struct {
		name string
		def  int
		to   *int
	}{
		{"COPYROOM_RELAY_PORT", 587, &c.Relay.Port},
		{"COPYROOM_MAX_MESSAGE_MB", 25, &maxMB},
		{"COPYROOM_STORAGE_MB", 1024, &storageMB},
		{"COPYROOM_KEEP_DAYS", 0, &keepDays},
		{"COPYROOM_SENDS_PER_HOUR", 200, &c.SendsPerHour},
		{"COPYROOM_SENDS_PER_DOMAIN_HOUR", 1000, &c.SendsPerDomainHour},
		{"COPYROOM_SENDS_PER_THREAD_HOUR", 20, &c.SendsPerThreadHour},
	} {
		v, err := strconv.Atoi(env(n.name, strconv.Itoa(n.def)))
		if err != nil || v < 0 {
			return c, fmt.Errorf("%s must be a whole number, 0 or more", n.name)
		}
		*n.to = v
	}
	if maxMB == 0 {
		return c, fmt.Errorf("COPYROOM_MAX_MESSAGE_MB must be at least 1")
	}
	if keepDays > 36500 {
		return c, fmt.Errorf("COPYROOM_KEEP_DAYS must be at most 36500")
	}
	c.MaxMessageBytes = int64(maxMB) << 20
	c.MaxStoredBytes, c.KeepFor = int64(storageMB)<<20, time.Duration(keepDays)*24*time.Hour
	return c, nil
}

func env(name, def string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return def
}
