package paths_test

import (
	"os"
	"testing"

	"github.com/ghokun/coyote/internal/paths"
)

func TestTokenRoundTripAndMode(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := paths.WriteToken("first"); err != nil {
		t.Fatal(err)
	}
	if err := paths.WriteToken("second"); err != nil {
		t.Fatal(err)
	}
	got, err := paths.ReadToken()
	if err != nil || got != "second" {
		t.Fatalf("ReadToken = %q, %v", got, err)
	}
	fi, err := os.Stat(paths.TokenPath())
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("token mode = %o, want 600", fi.Mode().Perm())
	}
	entries, _ := os.ReadDir(paths.ConfigDir())
	for _, e := range entries {
		if e.Name() != "api.token" && e.Name() != "tasks" {
			t.Errorf("stray file left behind: %s", e.Name())
		}
	}
}
