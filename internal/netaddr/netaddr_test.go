package netaddr

import (
	"net/http/httptest"
	"testing"
)

func TestLocalBase(t *testing.T) {
	for host, want := range map[string]string{
		"localhost:8080":          "http://localhost:8080",
		"127.0.0.1:8080":          "http://127.0.0.1:8080",
		"[::1]:8080":              "http://[::1]:8080",
		"app.localhost":           "http://app.localhost",
		"LOCALHOST.:8080":         "http://LOCALHOST.:8080",
		"mail.acme.com":           "",
		"192.168.0.7:8080":        "",
		"localhost.acme.com:8080": "",
	} {
		r := httptest.NewRequest("GET", "/llms.txt", nil)
		r.Host = host
		if got := LocalBase(r); got != want {
			t.Errorf("%s: got %q, want %q", host, got, want)
		}
	}
	r := httptest.NewRequest("GET", "https://localhost/llms.txt", nil)
	if got := LocalBase(r); got != "" {
		t.Errorf("over https: got %q", got)
	}
}
