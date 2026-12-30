package config

import (
	"os"
	"regexp"
	"testing"
)

// Before 5.1, Docker Compose works out ${A:-${B:?why}} by failing whenever B is missing, even if A is there.
func TestComposeRequiresNothingInsideADefault(t *testing.T) {
	for _, name := range []string{"../../compose.yml", "../../compose.sandbox.yml"} {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if bad := regexp.MustCompile(`\$\{\w+:?-[^}]*\$\{\w+:?\?`).Find(raw); bad != nil {
			t.Errorf("%s has %s", name, bad)
		}
	}
}
