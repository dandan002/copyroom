package relay

import (
	"strings"
	"testing"

	"github.com/dandan002/copyroom/internal/config"
)

func TestFor(t *testing.T) {
	for _, c := range []struct {
		id   string
		o    Options
		want config.Relay
	}{
		{"resend", Options{Pass: "k"}, config.Relay{Host: "smtp.resend.com", Port: 587, User: "resend", Pass: "k", TLS: "starttls"}},
		{"resend", Options{Pass: "k", Port: 2587}, config.Relay{Host: "smtp.resend.com", Port: 2587, User: "resend", Pass: "k", TLS: "starttls"}},
		// Its token is both.
		{"postmark", Options{Pass: "k"}, config.Relay{Host: "smtp.postmarkapp.com", Port: 587, User: "k", Pass: "k", TLS: "starttls"}},
		{"ses", Options{Region: "eu-west-1", User: "AKIA", Pass: "k"}, config.Relay{Host: "email-smtp.eu-west-1.amazonaws.com", Port: 587, User: "AKIA", Pass: "k", TLS: "starttls"}},
		// The password is what AWS's own example makes of its example key.
		{"ses", Options{Region: "us-west-2", User: "AKIA", Pass: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", AWSSecret: true}, config.Relay{Host: "email-smtp.us-west-2.amazonaws.com", Port: 587, User: "AKIA", Pass: "BF2PynzbSCAjX08zhZZnP/kW+T9P5zs/1Er0pi5vTEmd", TLS: "starttls"}},
		{"other", Options{Host: "Smtp.x.example", Port: 465, TLS: "tls"}, config.Relay{Host: "smtp.x.example", Port: 465, TLS: "tls"}},
		{"direct", Options{}, config.Relay{Direct: true}},
	} {
		got, err := For(c.id, c.o)
		if err != nil || got != c.want {
			t.Errorf("%s: got %+v, %v", c.id, got, err)
		}
		if ServiceID(got) != c.id {
			t.Errorf("%s looks like %s", c.id, ServiceID(got))
		}
	}
	for _, c := range []struct {
		id   string
		o    Options
		want string
	}{
		{"gmail", Options{}, "one of direct, ses"},
		{"ses", Options{User: "AKIA", Pass: "k"}, "--region"},
		{"ses", Options{Region: "us-west-2", Pass: "k"}, "--user"},
		{"resend", Options{}, "password is empty"},
		{"resend", Options{Pass: "k", AWSSecret: true}, "only for ses"},
		{"other", Options{Host: "https://x.example"}, "--host"},
		{"other", Options{Host: "x.example", TLS: "ssl"}, "--tls"},
	} {
		if _, err := For(c.id, c.o); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %+v: got %v", c.id, c.o, err)
		}
	}
}
