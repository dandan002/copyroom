package ops

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/dandan002/copyroom/internal/store"
)

// What's known about whether this server can deliver mail itself. A host can block port 25 whatever the dashboard says,
// so the server looks now and then, and keeps what it found for the dashboard and copyroom setup to show.
const directSetting = "direct-check"

// Direct is how the last look at whether this server can deliver mail itself went.
type Direct struct {
	At    time.Time `json:"at"`
	Steps []Step    `json:"steps"`
}

// Problem is the worst thing in the way of delivering mail, if there's one: what stops all of it, or else the first of
// what gets some of it refused.
func (d Direct) Problem() (worst Step, found bool) {
	for _, s := range d.Steps {
		if !s.Done && (!found || s.StopsMail() && !worst.StopsMail()) {
			worst, found = s, true
		}
	}
	return worst, found
}

// StopsMail is whether no mail can go out from this server until this check passes. Without the others, such as reverse
// DNS, some mail servers refuse its mail and some take it.
func (s Step) StopsMail() bool { return s.ID == "port" }

// SaveDirect keeps how a look at delivering mail directly went.
func SaveDirect(ctx context.Context, st *store.Store, steps []Step) error {
	raw, err := json.Marshal(Direct{At: time.Now(), Steps: steps})
	if err != nil {
		return err
	}
	return st.SetSetting(ctx, directSetting, raw)
}

// LastDirect is how the last look went. It has no steps if there hasn't been one.
func LastDirect(ctx context.Context, st *store.Store) (Direct, error) {
	var d Direct
	raw, err := st.Setting(ctx, directSetting)
	if errors.Is(err, store.ErrNotFound) {
		return d, nil
	}
	if err != nil {
		return d, err
	}
	return d, json.Unmarshal(raw, &d)
}
