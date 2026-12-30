// Package ui is how CopyRoom looks in a terminal: one way to say what's done, show what matters and ask a question.
//
// People see marks, colour and movement. Programs never do: whatever isn't going to a terminal is plain text, so agents
// and scripts can rely on it.
package ui

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/term"
	"golang.org/x/text/width"
)

// Terminal is what a command reads from and writes to.
type Terminal struct {
	In       io.Reader
	Out, Err io.Writer
	// People is whether someone is there to answer (In) or look (Out, Err), rather than another program.
	PeopleIn, PeopleOut, PeopleErr bool
	Colour                         bool
	Moves                          bool // whether what's been written can be drawn over
	Width                          int
	Raw                            func() (restore func(), err error) // hands over keys as they're pressed

	typed []byte // read, and not used yet
}

// Standard is the terminal this program was started from.
func Standard() Terminal {
	in, out, errs := int(os.Stdin.Fd()), int(os.Stdout.Fd()), int(os.Stderr.Fd())
	t := Terminal{In: os.Stdin, Out: os.Stdout, Err: os.Stderr, Width: 80}
	t.PeopleIn, t.PeopleOut, t.PeopleErr = term.IsTerminal(in), term.IsTerminal(out), term.IsTerminal(errs)
	for _, fd := range []int{out, errs} {
		if w, _, err := term.GetSize(fd); err == nil && w > 0 {
			t.Width = w
			break
		}
	}
	t.Moves = os.Getenv("TERM") != "dumb" && understandsCodes()
	t.Colour = t.Moves && os.Getenv("NO_COLOR") == ""
	t.Raw = func() (func(), error) {
		was, err := term.MakeRaw(in)
		if err != nil {
			return nil, err
		}
		return func() { term.Restore(in, was) }, nil
	}
	return t
}

// Asks is whether questions can be asked here and seen.
func (t *Terminal) Asks() bool { return t.PeopleIn && t.PeopleErr }

// Ink marks text up, or leaves it alone. Blue is for what's done and what to do next, and red for what went wrong, as
// in the dashboard. Both can be read on light and dark.
type Ink bool

func (i Ink) code(code, s string) string {
	if !i || s == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (i Ink) Bold(s string) string { return i.code("1", s) }
func (i Ink) Dim(s string) string  { return i.code("2", s) }
func (i Ink) Blue(s string) string { return i.code("38;5;69", s) }
func (i Ink) Red(s string) string  { return i.code("38;5;167", s) }

// Ink is for what goes to Out.
func (t *Terminal) Ink() Ink { return Ink(t.Colour && t.PeopleOut) }

// ErrInk is for what goes to Err.
func (t *Terminal) ErrInk() Ink { return Ink(t.Colour && t.PeopleErr) }

// Every line's text starts in the third column. The first is for its mark.
const gutter = "  "

// Done says something worked.
func (t *Terminal) Done(format string, args ...any) {
	s := fmt.Sprintf(format, args...)
	if t.PeopleOut {
		s = t.Ink().Blue("✓") + " " + s
	}
	fmt.Fprintln(t.Out, s)
}

// Note adds something quieter, to whoever's watching.
func (t *Terminal) Note(format string, args ...any) {
	s := fmt.Sprintf(format, args...)
	if t.PeopleErr {
		s = t.wrap(s, t.ErrInk().Dim)
	}
	fmt.Fprintln(t.Err, s)
}

// Warn says something to be careful of.
func (t *Terminal) Warn(format string, args ...any) {
	s := fmt.Sprintf(format, args...)
	if t.PeopleErr {
		s = t.ErrInk().Red("!") + t.wrap(s, nil)[1:]
	}
	fmt.Fprintln(t.Err, s)
}

// Failed says why a command didn't work.
func (t *Terminal) Failed(err error) {
	if !t.PeopleErr {
		fmt.Fprintln(t.Err, "copyroom:", err)
		return
	}
	first, rest, more := strings.Cut(err.Error(), "\n")
	fmt.Fprintln(t.Err, t.ErrInk().Red("✗")+t.wrap(sentence(first), nil)[1:])
	if more {
		for l := range strings.SplitSeq(strings.TrimRight(rest, "\n"), "\n") {
			if l != "" {
				l = gutter + l
			}
			fmt.Fprintln(t.Err, l)
		}
	}
}

// sentence starts with a capital, unless its first word is a name to be typed as it is.
func sentence(s string) string {
	word, _, _ := strings.Cut(s, " ")
	if word == "copyroom" || strings.ContainsFunc(word, func(r rune) bool { return !unicode.IsLetter(r) && r != '\'' && r != ',' }) {
		return s
	}
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:]
}

// The rest is for people only. Commands print something plainer for programs.

func (t *Terminal) print(s string) { fmt.Fprintln(t.Out, s) }

// Space leaves a line empty.
func (t *Terminal) Space() { t.print("") }

// Heading names what follows.
func (t *Terminal) Heading(s string) { t.print(gutter + t.Ink().Bold(s)) }

// Text is a sentence or more.
func (t *Terminal) Text(format string, args ...any) {
	t.print(t.wrap(fmt.Sprintf(format, args...), nil))
}

// Quiet is the same for what can be skipped.
func (t *Terminal) Quiet(format string, args ...any) {
	t.print(t.wrap(fmt.Sprintf(format, args...), t.Ink().Dim))
}

// Copy is something to take elsewhere, such as a link or a key. It's alone on its line and never cut or framed, so
// selecting it gets all of it and nothing else.
func (t *Terminal) Copy(s string) { t.print(gutter + t.Ink().Blue(s)) }

// Command is something to run.
func (t *Terminal) Command(s string) { t.print(gutter + t.Ink().Dim("$") + " " + t.Ink().Blue(s)) }

// Mark is how something stands.
type Mark int

const (
	Todo Mark = iota
	Next
	OK
	Bad
	// Unsure is what seems right but couldn't be checked.
	Unsure
)

func (t *Terminal) mark(m Mark) string {
	i := t.Ink()
	return [...]string{i.Dim("○"), i.Blue("›"), i.Blue("✓"), i.Red("✗"), i.Blue("?")}[m]
}

// Item is one line of a list.
type Item struct {
	Mark       Mark
	Name, Text string
}

// List shows items with their texts lined up.
func (t *Terminal) List(items []Item) {
	n := 0
	for _, i := range items {
		n = max(n, Columns(i.Name))
	}
	for _, i := range items {
		name, ink := Fit(i.Name, n), t.Ink()
		text := wrapTo(i.Text, max(t.Width-n-5, 20))
		for at, l := range text {
			lead := strings.Repeat(" ", n+2)
			if at == 0 {
				lead = t.mark(i.Mark) + " " + name
				if i.Mark == Next {
					lead = t.mark(i.Mark) + " " + ink.Bold(name)
				}
			}
			if i.Mark != Bad {
				l = ink.Dim(l)
			}
			t.print(strings.TrimRight(lead+"   "+l, " "))
		}
	}
}

// Field is a name and its value, for a few of them under each other. The value is never cut.
func (t *Terminal) Field(name string, size int, value string) {
	t.print(gutter + t.Ink().Dim(Fit(name, size)) + "  " + value)
}

// Table lines rows up under their heads. Programs get it too.
func (t *Terminal) Table(heads []string, rows [][]string) {
	size := make([]int, len(heads))
	for _, r := range append([][]string{heads}, rows...) {
		for i, c := range r {
			size[i] = max(size[i], Columns(c))
		}
	}
	line := func(r []string, how func(string) string) {
		var b strings.Builder
		for i, c := range r {
			if i < len(r)-1 {
				c = Fit(c, size[i]) + "  "
			}
			b.WriteString(c)
		}
		if s := strings.TrimRight(b.String(), " "); t.PeopleOut {
			t.print(gutter + how(s))
		} else {
			t.print(s)
		}
	}
	line(heads, t.Ink().Dim)
	for _, r := range rows {
		line(r, func(s string) string { return s })
	}
}

// wrap breaks text into lines that fit, each after the gutter.
func (t *Terminal) wrap(s string, how func(string) string) string {
	var out []string
	for part := range strings.SplitSeq(s, "\n") {
		for _, l := range wrapTo(part, min(max(t.Width-3, 20), 96)) {
			if how != nil {
				l = how(l)
			}
			if l != "" {
				l = gutter + l
			}
			out = append(out, l)
		}
	}
	if out[0] == "" {
		out[0] = gutter
	}
	return strings.Join(out, "\n")
}

// wrapTo breaks text between words. A word that's too long, such as a link, stays whole.
func wrapTo(s string, n int) []string {
	var lines []string
	now := ""
	for _, w := range strings.Fields(s) {
		if now != "" && Columns(now)+1+Columns(w) > n {
			lines, now = append(lines, now), ""
		}
		if now != "" {
			now += " "
		}
		now += w
	}
	return append(lines, now)
}

// Option adds a flag and what it's for to some help.
func (t *Terminal) Option(b *strings.Builder, indent, name, about string) {
	for _, l := range wrapTo(about, max(min(t.Width, 100)-len(indent)-25, 16)) {
		fmt.Fprintf(b, "%s%s  %s\n", indent, Fit(name, max(22, Columns(name))), t.Ink().Dim(l))
		name = ""
	}
}

// Wrap is text in lines of up to n columns.
func Wrap(s string, n int) []string { return wrapTo(s, n) }

// Columns is how wide text is in a terminal.
func Columns(s string) int {
	n := 0
	for _, r := range s {
		switch {
		case unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf):
		case width.LookupRune(r).Kind() == width.EastAsianWide, width.LookupRune(r).Kind() == width.EastAsianFullwidth:
			n += 2
		default:
			n++
		}
	}
	return n
}

// Fit cuts text to n columns, or pads it to them.
func Fit(s string, n int) string {
	if w := Columns(s); w <= n {
		return s + strings.Repeat(" ", n-w)
	}
	cut, w := "", 0
	for _, r := range s {
		if w += Columns(string(r)); w > n-1 {
			break
		}
		cut += string(r)
	}
	cut += "…"
	return cut + strings.Repeat(" ", max(0, n-Columns(cut)))
}

// UnlessStopped waits for something that can't itself be interrupted, such as someone typing.
func UnlessStopped[T any](ctx context.Context, read func() (T, error)) (T, error) {
	type result struct {
		v   T
		err error
	}
	done := make(chan result, 1)
	go func() {
		v, err := read()
		done <- result{v, err}
	}()
	select {
	case r := <-done:
		return r.v, r.err
	case <-ctx.Done():
		var none T
		return none, ctx.Err()
	}
}
