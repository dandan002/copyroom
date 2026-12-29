package ui

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"testing/iotest"
)

func TestFit(t *testing.T) {
	for _, s := range []string{"", "short", "a much longer line than that", "日本語のとても長い件名です", "👋 hello 👋 hello 👋", "e\u0301e\u0301e\u0301e\u0301e\u0301e\u0301e\u0301e\u0301e\u0301e\u0301e\u0301"} {
		if got := Fit(s, 10); Columns(got) != 10 {
			t.Errorf("%q takes %d columns: %q", s, Columns(got), got)
		}
	}
}

func asking(keys string) (*Terminal, *bytes.Buffer) {
	var out bytes.Buffer
	return &Terminal{In: strings.NewReader(keys), Out: &out, Err: &out, PeopleIn: true, PeopleOut: true, PeopleErr: true, Moves: true, Width: 60,
		Raw: func() (func(), error) { return func() {}, nil }}, &out
}

func TestAnswers(t *testing.T) {
	ctx := context.Background()
	for keys, want := range map[string]string{
		"billing\r":                "billing",
		" caf\u00e9x\x7f \r":       "caf\u00e9",
		"wrong\x15right\n":         "right",
		"one two\x17three\r":       "one three",
		"a\x1b[Db\x1b[200~c\x1b\r": "abc",
	} {
		term, _ := asking(keys)
		if got, err := term.Line(ctx, "Name", ""); got != want || err != nil {
			t.Errorf("%q: got %q, %v", keys, got, err)
		}
		// However it arrives.
		term, _ = asking("")
		term.In = iotest.OneByteReader(strings.NewReader(strings.ReplaceAll(keys, "\x1b", "")))
		if _, err := term.Line(ctx, "Name", ""); err != nil {
			t.Errorf("%q a byte at a time: %v", keys, err)
		}
	}
	for _, keys := range []string{"\x03", "abc\x03", "\x04"} {
		term, _ := asking(keys)
		if _, err := term.Line(ctx, "Name", ""); !errors.Is(err, ErrStopped) {
			t.Errorf("%q: got %v", keys, err)
		}
	}
}

// What's pasted or typed ahead is for the questions after.
func TestTypedAhead(t *testing.T) {
	ctx := context.Background()
	term, out := asking("msj_secret\rbilling\r\x1b[B\ry\nrest\n")
	secret, _ := term.Secret(ctx, "Token", "")
	name, _ := term.Line(ctx, "Name", "")
	at, _ := term.Choose(ctx, "Which?", []Choice{{Name: "a"}, {Name: "b"}})
	yes, _ := term.Confirm(ctx, "Sure?")
	rest, _ := term.ReadLine(ctx)
	if secret != "msj_secret" || name != "billing" || at != 1 || !yes || rest != "rest" {
		t.Errorf("got %q %q %d %v %q", secret, name, at, yes, rest)
	}
	if strings.Contains(out.String(), "secret") {
		t.Errorf("the secret showed: %q", out)
	}
}

func TestChoose(t *testing.T) {
	ctx := context.Background()
	var many []Choice
	for range 20 {
		many = append(many, Choice{Name: "x"})
	}
	for keys, want := range map[string]int{"\r": 0, "\x1b[A\r": 19, "jjk\r": 1, "\x1b[F\r": 19, "\x1b[B\x1bOB\r": 2} {
		term, _ := asking(keys)
		if got, err := term.Choose(ctx, "Which?", many); got != want || err != nil {
			t.Errorf("%q: got %d, %v", keys, got, err)
		}
	}
	term, _ := asking("\x03")
	if _, err := term.Choose(ctx, "Which?", many); !errors.Is(err, ErrStopped) {
		t.Errorf("got %v", err)
	}
	// Where nothing can be drawn over.
	term, out := asking("0\nabc\n3\n")
	term.Moves = false
	if got, err := term.Choose(ctx, "Which?", many); got != 2 || err != nil || strings.Contains(out.String(), "\x1b") {
		t.Errorf("got %d, %v, %q", got, err, out)
	}
}

func TestPlainForPrograms(t *testing.T) {
	var out, errs bytes.Buffer
	term := Terminal{Out: &out, Err: &errs, Colour: true, Moves: true, Width: 40}
	term.Done("Sent to %s", "ana")
	term.Table([]string{"ID", "NAME"}, [][]string{{"1", "Ana"}, {"22", ""}})
	term.Note("A note")
	term.Warn("Careful")
	stop := term.Wait("Waiting")
	stop()
	term.Failed(errors.New("it's gone"))
	if out.String() != "Sent to ana\nID  NAME\n1   Ana\n22\n" || errs.String() != "A note\nCareful\ncopyroom: it's gone\n" {
		t.Errorf("got %q %q", out.String(), errs.String())
	}
}

func TestSentence(t *testing.T) {
	for in, want := range map[string]string{
		"there's no agent":            "There's no agent",
		"a.example hasn't been added": "a.example hasn't been added",
		"copyroom is":                 "copyroom is",
		"--tls must be":               "--tls must be",
	} {
		if got := sentence(in); got != want {
			t.Errorf("got %q", got)
		}
	}
}
