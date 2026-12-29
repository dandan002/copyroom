package ui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Questions go to Err, so what a command prints can still be sent elsewhere.

// ErrStopped is someone pressing Ctrl-C, or Ctrl-D, instead of answering.
var ErrStopped = errors.New("stopped")

// next is one key: what it typed, or for an arrow and the like, its code.
func (t *Terminal) next(ctx context.Context) (string, error) {
	for !whole(t.typed) {
		b, err := UnlessStopped(ctx, func() ([]byte, error) {
			b := make([]byte, 256)
			n, err := t.In.Read(b)
			if n > 0 {
				err = nil
			}
			return b[:n], err
		})
		if err != nil {
			return "", err
		}
		t.typed = append(t.typed, b...)
	}
	n := 1
	if t.typed[0] == 0x1b {
		n = codeLength(t.typed)
	} else if t.typed[0] >= utf8.RuneSelf {
		_, n = utf8.DecodeRune(t.typed)
	}
	key := string(t.typed[:n])
	t.typed = t.typed[n:]
	return key, nil
}

func whole(b []byte) bool { return len(b) > 0 && (b[0] == 0x1b || utf8.FullRune(b)) }

// codeLength is how much of what was typed is one escape code. One is sent all at once, so Escape alone is just that.
func codeLength(b []byte) int {
	if len(b) < 2 || b[1] != '[' && b[1] != 'O' {
		return 1
	}
	for i := 2; i < len(b); i++ {
		if b[i] >= 0x40 && b[i] <= 0x7e {
			return i + 1
		}
	}
	return len(b)
}

// ReadLine reads no further than the end of the line, so what follows is still there.
func (t *Terminal) ReadLine(ctx context.Context) (string, error) {
	return UnlessStopped(ctx, func() (string, error) {
		var out []byte
		b := make([]byte, 1)
		for {
			early := len(t.typed) > 0 // typed before it was asked for, when Enter was still \r
			if early {
				b[0], t.typed = t.typed[0], t.typed[1:]
			} else if n, err := t.In.Read(b); n == 0 {
				if err == io.EOF && len(out) > 0 {
					err = nil
				}
				if err != nil {
					return "", err
				}
				continue
			}
			if b[0] == '\n' || early && b[0] == '\r' {
				return strings.TrimSuffix(string(out), "\r"), nil
			}
			out = append(out, b[0])
		}
	})
}

func (t *Terminal) question(q, hint string) string {
	s := t.ErrInk().Blue("?") + " " + t.ErrInk().Bold(q)
	if hint != "" {
		s += " " + t.ErrInk().Dim("("+hint+")")
	}
	return s + " "
}

// answered replaces a question with its answer.
func (t *Terminal) answered(q, a string) {
	if a != "" {
		q = q + " "
	}
	fmt.Fprintf(t.Err, "\r\x1b[J%s %s%s\n", t.ErrInk().Blue("✓"), q, t.ErrInk().Dim(Fit(a, min(Columns(a), max(t.Width-Columns(q)-4, 8)))))
}

// Line asks for something short.
func (t *Terminal) Line(ctx context.Context, q, hint string) (string, error) {
	return t.line(ctx, q, hint, false)
}

// Secret asks for something nobody looking on should see. A dot shows for each letter, so it's clear a paste worked.
func (t *Terminal) Secret(ctx context.Context, q, hint string) (string, error) {
	return t.line(ctx, q, hint, true)
}

func (t *Terminal) line(ctx context.Context, q, hint string, hide bool) (string, error) {
	restore, err := t.Raw()
	if err != nil {
		return "", err
	}
	defer restore()
	var in []rune
	draw := func() {
		shown := string(in)
		if hide {
			shown = strings.Repeat("•", len(in))
		}
		if !t.Moves {
			return
		}
		h := hint
		if len(in) > 0 {
			h = ""
		}
		// What doesn't fit on the line gives way to what was typed last.
		room := max(t.Width-Columns(q)-5, 8)
		for Columns(shown) > room {
			_, n := utf8.DecodeRuneInString(shown)
			shown = shown[n:]
		}
		if h != "" {
			// The hint sits where the answer goes, until there is one.
			h = Fit(h, min(Columns(h), room))
			fmt.Fprintf(t.Err, "\r%s%s\x1b[K\x1b[%dD", t.question(q, ""), t.ErrInk().Dim(h), Columns(h))
			return
		}
		fmt.Fprintf(t.Err, "\r%s%s\x1b[K", t.question(q, ""), shown)
	}
	if !t.Moves {
		fmt.Fprint(t.Err, t.question(q, hint))
	}
	draw()
	for {
		key, err := t.next(ctx)
		if err != nil {
			fmt.Fprint(t.Err, "\r\n")
			return "", err
		}
		switch key {
		case "\r", "\n":
			a := strings.TrimSpace(string(in))
			if !t.Moves {
				fmt.Fprint(t.Err, "\r\n")
			} else if hide {
				restore()
				t.answered(q, strings.Repeat("•", min(len(in), 12)))
			} else {
				restore()
				t.answered(q, a)
			}
			return a, nil
		case "\x03":
			fmt.Fprint(t.Err, "\r\n")
			return "", ErrStopped
		case "\x04":
			if len(in) == 0 {
				fmt.Fprint(t.Err, "\r\n")
				return "", ErrStopped
			}
		case "\x7f", "\b":
			if len(in) > 0 {
				in = in[:len(in)-1]
				if !t.Moves && !hide {
					fmt.Fprint(t.Err, "\b \b")
				}
			}
		case "\x15":
			in = nil
		case "\x17":
			s := strings.TrimRightFunc(string(in), unicode.IsSpace)
			in = []rune(s[:strings.LastIndexFunc(s, unicode.IsSpace)+1])
		default:
			if r, _ := utf8.DecodeRuneInString(key); unicode.IsPrint(r) {
				in = append(in, r)
				if !t.Moves && !hide {
					fmt.Fprint(t.Err, key)
				}
			}
		}
		if len(t.typed) == 0 { // once for a paste, not for each letter
			draw()
		}
	}
}

// Confirm asks a yes or no question. Anything but yes is no.
func (t *Terminal) Confirm(ctx context.Context, q string) (bool, error) {
	fmt.Fprint(t.Err, t.question(q, "y/N"))
	a, err := t.ReadLine(ctx)
	if err == io.EOF {
		fmt.Fprintln(t.Err)
		err = nil
	}
	a = strings.ToLower(strings.TrimSpace(a))
	return a == "y" || a == "yes", err
}

// Choice is one of the answers to choose from.
type Choice struct{ Name, About string }

// How many choices show at once. The rest scroll.
const tall = 8

// Choose asks for one of a few, and returns which.
func (t *Terminal) Choose(ctx context.Context, q string, choices []Choice) (int, error) {
	if !t.Moves {
		return t.number(ctx, q, choices)
	}
	restore, err := t.Raw()
	if err != nil {
		return 0, err
	}
	defer restore()
	ink, size := t.ErrInk(), 0
	for _, c := range choices {
		size = max(size, Columns(c.Name))
	}
	size = min(size, max(t.Width-4, 8))
	shown := min(len(choices), tall)
	at, top := 0, 0
	draw := func() {
		if at < top {
			top = at
		} else if at >= top+shown {
			top = at - shown + 1
		}
		var b strings.Builder
		b.WriteString("\r\x1b[J" + t.question(q, "") + "\r\n")
		for i, c := range choices[top : top+shown] {
			about := ""
			if room := t.Width - size - 6; room > 12 && c.About != "" {
				about = "  " + ink.Dim(Fit(c.About, min(Columns(c.About), room)))
			}
			if top+i == at {
				b.WriteString(ink.Blue("› "+Fit(c.Name, size)) + about + "\r\n")
			} else {
				b.WriteString("  " + Fit(c.Name, size) + about + "\r\n")
			}
		}
		help := "↑↓ move   enter choose"
		if len(choices) > shown {
			help += fmt.Sprintf("   %d of %d", at+1, len(choices))
		}
		b.WriteString("  " + ink.Dim(Fit(help, min(Columns(help), max(t.Width-3, 8)))))
		fmt.Fprintf(&b, "\x1b[%dA", shown+1)
		fmt.Fprint(t.Err, b.String())
	}
	fmt.Fprint(t.Err, "\x1b[?25l")
	defer fmt.Fprint(t.Err, "\x1b[?25h")
	// Room for all of it first, so that drawing at the bottom of the screen doesn't scroll each time.
	fmt.Fprintf(t.Err, "%s\x1b[%dA", strings.Repeat("\r\n", shown+1), shown+1)
	for {
		draw()
		key, err := t.next(ctx)
		if err != nil {
			fmt.Fprint(t.Err, "\r\x1b[J")
			return 0, err
		}
		switch key {
		case "\x1b[A", "\x1bOA", "k", "\x10":
			at = (at + len(choices) - 1) % len(choices)
		case "\x1b[B", "\x1bOB", "j", "\x0e", "\t":
			at = (at + 1) % len(choices)
		case "\x1b[H", "\x1b[1~":
			at = 0
		case "\x1b[F", "\x1b[4~":
			at = len(choices) - 1
		case "\r", "\n":
			restore()
			t.answered(q, choices[at].Name)
			return at, nil
		case "\x03", "\x04", "\x1b":
			fmt.Fprint(t.Err, "\r\x1b[J")
			return 0, ErrStopped
		}
	}
}

// number is Choose for terminals where nothing can be drawn over.
func (t *Terminal) number(ctx context.Context, q string, choices []Choice) (int, error) {
	for i, c := range choices {
		fmt.Fprintf(t.Err, "%3d  %s\n", i+1, c.Name)
	}
	for {
		fmt.Fprint(t.Err, t.question(q, fmt.Sprintf("1 to %d", len(choices))))
		a, err := t.ReadLine(ctx)
		if err != nil {
			return 0, err
		}
		if n, err := strconv.Atoi(strings.TrimSpace(a)); err == nil && n >= 1 && n <= len(choices) {
			return n - 1, nil
		}
	}
}
