package limit

import (
	"testing"
	"time"
)

func TestWindow(t *testing.T) {
	w := Window[string]{Max: 2, For: 100 * time.Millisecond}
	take := func(key string, want bool) {
		t.Helper()
		if got := w.Take(key); got != want {
			t.Errorf("%s: %v", key, got)
		}
	}
	take("a", true)
	take("a", true)
	take("a", false)
	take("b", true)
	w.Forget("a")
	take("a", true)
	time.Sleep(150 * time.Millisecond)
	take("b", true)
	take("b", true)
	take("b", false)
	if len(w.times) != 1 {
		t.Errorf("remembers %v", w.times)
	}
}
