package dashboard

import (
	"cmp"
	"html"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/dandan002/copyroom/internal/api"
	"github.com/dandan002/copyroom/internal/config"
)

var (
	docsLink  = regexp.MustCompile(` href="/docs(/[^"#]*)?([#"])`)
	langLink  = regexp.MustCompile(` href="\?lang=(\w+)"`)
	assetLink = regexp.MustCompile(`"/dashboard(/static/[^"]+")`)
)

// Site is the docs as a website of their own, for people without a server yet: each file by its path. The examples use
// a made-up server's address. There's nothing running to remember a language, so each language has its own pages.
func Site(address string) (map[string][]byte, error) {
	// What a server has unless it's told otherwise.
	cfg := config.Config{Hostname: "mail.example.com", BaseURL: "https://mail.example.com", MaxMessageBytes: 25 << 20, SendsPerHour: 200, SendsPerDomainHour: 1000, MaxStoredBytes: 1024 << 20, SendsPerThreadHour: 20}
	d := New(cfg, "", nil, nil, nil, nil, nil, nil, nil)
	files := map[string][]byte{
		"llms.txt":  []byte(api.Instructions(cfg.BaseURL)),
		"setup.txt": []byte(api.Setup),
		// Styles and scripts have their content's hash in their address, so they never go stale.
		"_headers": []byte(`/*
  X-Content-Type-Options: nosniff
  Referrer-Policy: strict-origin-when-cross-origin
  Content-Security-Policy: default-src 'self'; style-src-attr 'unsafe-inline'; img-src 'self' data:; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'
/static/*
  Cache-Control: public, max-age=31536000, immutable
`),
	}
	for name, a := range d.assets {
		files["static/"+name] = a.data
	}
	for _, l := range docLangs {
		b, err := clients.ReadFile("client/" + l.Client)
		if err != nil {
			return nil, err
		}
		files[l.Client] = d.client(b)
	}
	// The first language is at the top, and others are under their name.
	prefix := func(lang string) string {
		if lang == docLangs[0].ID {
			return ""
		}
		return "/" + lang
	}
	add := func(file, name, lang, at string, v view) error {
		v.Host, v.BaseURL = cfg.Hostname, cfg.BaseURL
		// Search engines are sent to one of the languages.
		v.Site = address + cmp.Or(at, "/")
		page, err := d.execute(name, "layout", time.UTC, v)
		if err != nil {
			return err
		}
		s := docsLink.ReplaceAllStringFunc(string(page), func(m string) string {
			p := docsLink.FindStringSubmatch(m)
			if path.Ext(p[1]) != "" { // a client
				return ` href="` + p[1] + p[2]
			}
			return ` href="` + cmp.Or(prefix(lang)+p[1], "/") + p[2]
		})
		s = langLink.ReplaceAllStringFunc(s, func(m string) string {
			return ` href="` + html.EscapeString(cmp.Or(prefix(langLink.FindStringSubmatch(m)[1])+at, "/")) + `"`
		})
		files[file] = []byte(assetLink.ReplaceAllString(s, `"$1`))
		return nil
	}
	for _, l := range docLangs {
		for _, p := range docPages {
			at := strings.TrimPrefix(p.Path, "/docs")
			file := strings.TrimPrefix(cmp.Or(prefix(l.ID)+at, "/index"), "/") + ".html"
			if err := add(file, "docs-"+p.ID, l.ID, at, d.docView(p, l)); err != nil {
				return nil, err
			}
		}
	}
	return files, add("404.html", "problem", docLangs[0].ID, "", view{Title: "Not found", Docs: docPages, D: "This page doesn't exist or was removed."})
}
