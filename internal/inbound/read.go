package inbound

import (
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/emersion/go-smtp"
)

const (
	// What's larger than this waits on disk while it arrives, however slowly, and is only then read into memory, by a
	// few connections at a time.
	small       = 256 << 10
	largeAtOnce = 4
	turnWait    = 2 * time.Minute
)

// read is an email as it was sent. done is called when it's no longer needed.
func (b *backend) read(r io.Reader) (raw []byte, done func(), err error) {
	raw, err = io.ReadAll(io.LimitReader(r, small+1))
	if err != nil {
		return nil, nil, b.unread(err)
	}
	if len(raw) <= small {
		return raw, func() {}, nil
	}
	f, err := os.CreateTemp(b.dir, "incoming-*")
	if err != nil {
		return nil, nil, b.unread(fmt.Errorf("making room for an email: %w", err))
	}
	// Gone from the folder at once where that's possible, so that a crash leaves nothing behind.
	os.Remove(f.Name())
	defer func() { f.Close(); os.Remove(f.Name()) }()
	if _, err := f.Write(raw); err != nil {
		return nil, nil, b.unread(err)
	}
	raw = nil
	size, err := io.Copy(f, r)
	if err != nil {
		return nil, nil, b.unread(err)
	}
	size += small + 1

	select {
	case b.large <- struct{}{}:
	case <-time.After(turnWait):
		return nil, nil, b.unread(errors.New("too many large emails at once"))
	}
	done = func() { <-b.large }
	raw = make([]byte, size)
	if _, err := f.ReadAt(raw, 0); err != nil {
		done()
		return nil, nil, b.unread(err)
	}
	return raw, done, nil
}

// unread is the answer when an email couldn't be read. Unless it's the email's fault, such as its size, the sender
// should try again.
func (b *backend) unread(err error) error {
	var said *smtp.SMTPError
	if errors.As(err, &said) {
		return said
	}
	b.log.Warn("couldn't read an email", "err", err)
	return tryLater
}
