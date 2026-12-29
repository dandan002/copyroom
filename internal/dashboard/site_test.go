package dashboard

import (
	"html"
	"os"
	"strings"
	"testing"
)

// Every link on the docs' own website goes to something on it, and nothing on it needs a server.
func TestSite(t *testing.T) {
	files, err := Site("https://docs.example.com")
	if err != nil {
		t.Fatal(err)
	}
	find := func(to string) (string, bool) {
		to, _, _ = strings.Cut(strings.TrimPrefix(to, "/"), "?")
		if to == "" {
			to = "index"
		}
		if b, ok := files[to]; ok {
			return string(b), true
		}
		b, ok := files[to+".html"]
		return string(b), ok
	}
	pages := 0
	for name, b := range files {
		if !strings.HasSuffix(name, ".html") {
			continue
		}
		pages++
		page := string(b)
		for _, not := range []string{`"/dashboard`, `"/docs`, "noindex", "this server's address"} {
			if strings.Contains(page, not) {
				t.Errorf("%s has %s", name, not)
			}
		}
		for _, to := range every(` (?:href|src)="([^"]+)"`, page) {
			to, at, _ := strings.Cut(html.UnescapeString(to), "#")
			if strings.HasPrefix(to, "https://") {
				continue
			}
			there, ok := page, true
			if to != "" {
				there, ok = find(to)
			}
			if !ok || at != "" && !strings.Contains(there, ` id="`+at+`"`) {
				t.Errorf("%s links to %s#%s, which isn't there", name, to, at)
			}
		}
	}
	// The first page sends agents here.
	if start, _ := find("/"); !strings.Contains(start, "https://docs.copyroom.dev/setup.txt") || !strings.HasPrefix(string(files["setup.txt"]), "# Set up CopyRoom") {
		t.Error("the setup guide isn't there")
	}
	if pages != len(docPages)*len(docLangs)+1 {
		t.Errorf("there are %d pages", pages)
	}
	if p, _ := find("/python/api"); !strings.Contains(p, "from copyroom import") || !strings.Contains(p, `href="/api"`) || !strings.Contains(p, `href="/python/run"`) {
		t.Error("the Python pages aren't in Python, or don't lead to each other")
	}
	// The limits it states are the ones a server has unless it's told otherwise.
	run, _ := find("/run")
	for _, s := range []string{"200 recipients an hour, and send 20 emails an hour in one conversation", "together can write to 1,000", "1,000 unless you change it", "can have 1,024 MB of mail", "1,024 unless you change it", "200 unless you change it", "20 unless you change it", "25 unless you change it"} {
		if !strings.Contains(run, s) {
			t.Errorf("the run page doesn't say %q", s)
		}
	}
	if b, _ := os.ReadFile("../config/config.go"); !strings.Contains(string(b), `_MAX_MESSAGE_MB", 25,`) || !strings.Contains(string(b), `_SENDS_PER_HOUR", 200,`) || !strings.Contains(string(b), `_SENDS_PER_DOMAIN_HOUR", 1000,`) || !strings.Contains(string(b), `_STORAGE_MB", 1024,`) || !strings.Contains(string(b), `_SENDS_PER_THREAD_HOUR", 20,`) {
		t.Error("a server's usual limits have changed, so Site's have to")
	}
}
