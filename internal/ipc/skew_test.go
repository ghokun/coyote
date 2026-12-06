package ipc_test

import (
	"strings"
	"testing"

	"github.com/ghokun/coyote/internal/ipc"
)

func TestVersionSkew(t *testing.T) {
	cases := []struct {
		daemon, client string
		warn           bool
	}{
		{"1.0.0", "1.0.0", false},
		{"1.0.0", "1.1.0", true},
		{"development", "1.1.0", false},
		{"1.0.0", "development", false},
		{"", "1.0.0", false},
	}
	for _, c := range cases {
		msg := ipc.VersionSkew(c.daemon, c.client)
		if (msg != "") != c.warn {
			t.Errorf("VersionSkew(%q, %q) = %q, want warning=%v", c.daemon, c.client, msg, c.warn)
		}
		if c.warn && !strings.Contains(msg, c.daemon) {
			t.Errorf("warning %q does not name the daemon version", msg)
		}
	}
}
