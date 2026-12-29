package ui

import (
	"fmt"
	"sync"
	"time"
)

var frames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// Wait shows that something's going on, until the function it returns is called. Nothing of it stays, and what's over
// in a moment never shows. Nothing else may be written before then.
func (t *Terminal) Wait(what string) (stop func()) { return t.WaitSince(what, time.Now()) }

// WaitSince is Wait for something that began earlier.
func (t *Terminal) WaitSince(what string, began time.Time) (stop func()) {
	if !t.PeopleErr || !t.Moves {
		return func() {}
	}
	ink, quit, gone := t.ErrInk(), make(chan struct{}), make(chan struct{})
	what = Fit(what, min(Columns(what), max(t.Width-12, 10)))
	go func() {
		defer close(gone)
		select {
		case <-quit:
			return
		case <-time.After(150 * time.Millisecond):
		}
		tick := time.NewTicker(80 * time.Millisecond)
		defer tick.Stop()
		fmt.Fprint(t.Err, "\x1b[?25l")
		defer fmt.Fprint(t.Err, "\r\x1b[K\x1b[?25h")
		for i := 0; ; i++ {
			long := ""
			if d := time.Since(began); d >= 2*time.Second {
				long = " " + ink.Dim(d.Truncate(time.Second).String())
			}
			fmt.Fprintf(t.Err, "\r%s %s%s\x1b[K", ink.Blue(frames[i%len(frames)]), what, long)
			select {
			case <-quit:
				return
			case <-tick.C:
			}
		}
	}()
	return sync.OnceFunc(func() { close(quit); <-gone })
}
