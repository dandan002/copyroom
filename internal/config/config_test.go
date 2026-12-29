package config

import (
	"os"
	"testing"
)

func TestOldNames(t *testing.T) {
	t.Setenv("COPYROOM_DATABASE_URL", "postgres://db")
	t.Setenv("MAILSEND_HOSTNAME", "mail.old-name.dev")
	t.Setenv("COPYROOM_HOSTNAME", "") // so it's put back afterwards
	t.Setenv("MAILSEND_SENDS_PER_HOUR", "7")
	t.Setenv("COPYROOM_SENDS_PER_HOUR", "9")
	os.Unsetenv("COPYROOM_HOSTNAME")
	AcceptOldNames()
	c, err := FromEnv()
	if err != nil || c.Hostname != "mail.old-name.dev" || c.SendsPerHour != 9 {
		t.Errorf("got %q and %d (%v), want the old hostname and the new limit", c.Hostname, c.SendsPerHour, err)
	}
}

// Without a name the internet can find there's no mail, so there's no server either.
func TestNeedsPublicName(t *testing.T) {
	t.Setenv("COPYROOM_DATABASE_URL", "postgres://db")
	for name, ok := range map[string]bool{
		"mail.acme.com": true, "MAIL.Acme.com.": true, "acme.co.uk": true, "xn--bcher-kva.ch": true, "mail.localhost.dev": true,
		"": false, "localhost": false, "app.localhost": false, "server": false, "nas.local": false, "ip-10-0-0-1.ec2.internal": false,
		"203.0.113.9": false, "2001:db8::1": false, "mail.example.com": false, "https://mail.acme.com": false, "mail acme.com": false, "-a.acme.com": false,
	} {
		t.Setenv("COPYROOM_HOSTNAME", name)
		if _, err := FromEnv(); (err == nil) != ok {
			t.Errorf("%q: %v", name, err)
		}
	}
	t.Setenv("COPYROOM_HOSTNAME", "mail.acme.com")
	for url, ok := range map[string]bool{"": true, "https://agents.acme.com/": true, "http://localhost:8080": false, "http://127.0.0.1": false, "agents.acme.com": false} {
		t.Setenv("COPYROOM_BASE_URL", url)
		if c, err := FromEnv(); (err == nil) != ok || ok && c.BaseURL == "" {
			t.Errorf("%q: %q, %v", url, c.BaseURL, err)
		}
	}
	// Only the sandbox does without, and it can't send real mail by itself.
	t.Setenv("COPYROOM_HOSTNAME", "")
	t.Setenv("COPYROOM_BASE_URL", "http://localhost:8080")
	t.Setenv("COPYROOM_SANDBOX", "true")
	if c, err := FromEnv(); err != nil || c.Hostname != "localhost" || c.BaseURL != "http://localhost:8080" {
		t.Errorf("the sandbox: %+v, %v", c, err)
	}
	t.Setenv("COPYROOM_SEND_DIRECT", "true")
	if _, err := FromEnv(); err == nil {
		t.Error("the sandbox would send real mail")
	}
}

// A computer at home gets its mail through Resend, so it can do without a web address of its own, but not a name.
func TestReceivesThroughResend(t *testing.T) {
	t.Setenv("COPYROOM_DATABASE_URL", "postgres://db")
	t.Setenv("COPYROOM_HOSTNAME", "mail.acme.com")
	t.Setenv("COPYROOM_BASE_URL", "http://localhost:8080")
	t.Setenv("COPYROOM_RECEIVE", "resend")
	if c, err := FromEnv(); err != nil || !c.ViaResend || !c.Private() || c.MX() != "" {
		t.Errorf("got %+v, %v", c, err)
	}
	t.Setenv("COPYROOM_BASE_URL", "")
	if c, err := FromEnv(); err != nil || c.Private() || c.BaseURL != "https://mail.acme.com" {
		t.Errorf("with a tunnel: %q, %v", c.BaseURL, err)
	}
	for _, bad := range [][2]string{{"COPYROOM_HOSTNAME", ""}, {"COPYROOM_SEND_DIRECT", "true"}, {"COPYROOM_RECEIVE", "home"}} {
		t.Run(bad[0], func(t *testing.T) {
			t.Setenv(bad[0], bad[1])
			if _, err := FromEnv(); err == nil {
				t.Error("allowed")
			}
		})
	}
}
