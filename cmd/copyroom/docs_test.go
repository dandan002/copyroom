package main

import (
	"flag"
	"io"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/dandan002/copyroom/internal/api"
	"github.com/dandan002/copyroom/internal/ui"
)

// The docs list the server's commands by hand, so they're checked against the real ones, as is help.
func TestDocsListCommands(t *testing.T) {
	b, err := os.ReadFile("../../internal/dashboard/templates/docs-commands.html")
	if err != nil {
		t.Fatal(err)
	}
	said := map[string]bool{}
	for _, m := range regexp.MustCompile(`<b><code>copyroom ([a-z -]+?)(?: &lt;|</code>)`).FindAllStringSubmatch(string(b), -1) {
		said[m[1]] = true
		if _, ok := commands[m[1]]; !ok {
			t.Errorf("the docs list %q, which doesn't exist", m[1])
		}
	}
	listed := help(&ui.Terminal{Width: 80})
	for c := range commands {
		if !said[c] {
			t.Errorf("the docs don't list %q", c)
		}
		if !strings.Contains(listed, "\n  "+c) {
			t.Errorf("help doesn't list %q", c)
		}
	}
}

// Agents run what the setup guide says as it's written, so its commands and their flags have to exist.
func TestSetupGuideCommands(t *testing.T) {
	seen := 0
	for _, line := range strings.Split(api.Setup, "\n") {
		if !strings.HasPrefix(line, "    ") && !strings.Contains(line, `"cd copyroom`) {
			continue
		}
		_, after, ok := strings.Cut(line, "exec -T copyroom copyroom ")
		if !ok {
			_, after, ok = strings.Cut(line, "exec copyroom copyroom ")
		}
		if !ok {
			after, ok = strings.CutPrefix(line, "    copyroom ")
		}
		if !ok {
			continue
		}
		after, _, _ = strings.Cut(after, `"`)
		words := strings.Fields(after)
		c, ok := commands[words[0]]
		if words = words[1:]; !ok && len(words) > 0 {
			c, ok = commands[strings.Fields(after)[0]+" "+words[0]]
			words = words[1:]
		}
		if !ok {
			t.Errorf("there's no such command: %s", line)
			continue
		}
		seen++
		fs := flag.NewFlagSet("", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		if c.flags != nil {
			c.flags(&admin{}, fs)
		}
		if err := fs.Parse(words[c.args:]); err != nil || fs.NArg() > 0 {
			t.Errorf("%s: %v", line, err)
		}
	}
	if seen < 6 {
		t.Errorf("only found %d commands", seen)
	}
}
