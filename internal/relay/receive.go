package relay

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dandan002/copyroom/internal/config"
)

// Resend can receive a domain's mail and keep it until it's asked for. That's how mail gets to a computer the internet
// can't reach.

const resendReceived = "https://api.resend.com/emails/receiving"

// Received is an email waiting at Resend.
type Received struct {
	ID string
	At time.Time
}

// Email is all there is to know about one of them.
type Email struct {
	To, Cc, Bcc []string
	ReceivedFor []string `json:"received_for"`
	// Authentication is what Resend found when it arrived.
	Authentication *struct{ SPF, DKIM, DMARC string }
	Raw            *struct {
		URL string `json:"download_url"`
	}
}

// Waiting is the mail that arrived since a time, in any order.
func Waiting(ctx context.Context, client *http.Client, r config.Relay, since time.Time) (all []Received, err error) {
	q := url.Values{"limit": {"100"}, "start_date": {since.UTC().Format("2006-01-02T15:04:05.000Z")}}
	for {
		var page struct {
			HasMore bool `json:"has_more"`
			Data    []struct {
				ID        string
				CreatedAt string `json:"created_at"`
			}
		}
		if err := resend(ctx, client, r.Pass, "GET", resendReceived+"?"+q.Encode(), nil, &page); err != nil {
			return nil, err
		}
		for _, e := range page.Data {
			at, err := resendTime(e.CreatedAt)
			if err != nil {
				return nil, err
			}
			all = append(all, Received{e.ID, at})
		}
		if !page.HasMore || len(page.Data) == 0 {
			return all, nil
		}
		q.Set("after", page.Data[len(page.Data)-1].ID)
	}
}

func resendTime(s string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05Z07", "2006-01-02 15:04:05Z07:00"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("Resend gave a time that can't be read: %q", s)
}

// ErrTooLarge is an email over the size limit.
var ErrTooLarge = errors.New("the email is too large")

// Fetch is an email with its source as it was sent.
func Fetch(ctx context.Context, client *http.Client, r config.Relay, id string, most int64) (e Email, raw []byte, err error) {
	if err := resend(ctx, client, r.Pass, "GET", resendReceived+"/"+url.PathEscape(id)+"?html_format=cid", nil, &e); err != nil {
		return e, nil, err
	}
	if e.Raw == nil || !strings.HasPrefix(e.Raw.URL, "https://") {
		return e, nil, errors.New("Resend doesn't have the email's source")
	}
	// The link is signed, and goes to another host, so the key stays out of it.
	req, err := http.NewRequestWithContext(ctx, "GET", e.Raw.URL, nil)
	if err != nil {
		return e, nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return e, nil, fmt.Errorf("couldn't fetch the email from Resend: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return e, nil, fmt.Errorf("couldn't fetch the email from Resend: %s", res.Status)
	}
	raw, err = io.ReadAll(io.LimitReader(res.Body, most+1))
	if err != nil {
		return e, nil, fmt.Errorf("couldn't fetch the email from Resend: %w", err)
	}
	if int64(len(raw)) > most {
		return e, nil, ErrTooLarge
	}
	return e, raw, nil
}
