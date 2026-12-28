package api

import (
	_ "embed"
	"net/http"
	"strings"
)

//go:embed llms.txt
var llms string

// Setup tells an agent how to set a server up for someone: where to run it, installing it, DNS and sending. It's the
// same on every server.
//
//go:embed setup.txt
var Setup string

func (a *API) setup(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte(Setup))
}

// instructions tell an agent how to use this server, starting from nothing.
func (a *API) instructions(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte(strings.ReplaceAll(llms, "{{base}}", a.cfg.BaseURL)))
}
