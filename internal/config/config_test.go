package config

import (
	"os"
	"testing"
)

func TestOldNames(t *testing.T) {
	t.Setenv("COPYROOM_DATABASE_URL", "postgres://db")
	t.Setenv("MAILSEND_HOSTNAME", "old.example")
	t.Setenv("COPYROOM_HOSTNAME", "") // so it's put back afterwards
	t.Setenv("MAILSEND_SENDS_PER_HOUR", "7")
	t.Setenv("COPYROOM_SENDS_PER_HOUR", "9")
	os.Unsetenv("COPYROOM_HOSTNAME")
	AcceptOldNames()
	c, err := FromEnv()
	if err != nil || c.Hostname != "old.example" || c.SendsPerHour != 9 {
		t.Errorf("got %q and %d (%v), want the old hostname and the new limit", c.Hostname, c.SendsPerHour, err)
	}
}
