package ipc_test

import (
	"testing"

	"github.com/ghokun/coyote/internal/ipc"
)

func TestParseAPIAddr(t *testing.T) {
	cases := []struct {
		addr   string
		remote bool
		ok     bool
	}{
		{"127.0.0.1:24124", false, true},
		{"localhost:24124", false, true},
		{"[::1]:24124", false, true},
		{"0.0.0.0:24124", false, false},
		{":24124", false, false},
		{"192.168.1.5:24124", false, false},
		{"192.168.1.5:24124", true, true},
		{"0.0.0.0:24124", true, true},
		{"127.0.0.1", false, false},
		{"127.0.0.1:notaport", false, false},
		{"127.0.0.1:0", false, false},
		{"", false, false},
	}
	for _, c := range cases {
		_, _, err := ipc.ParseAPIAddr(c.addr, c.remote)
		if (err == nil) != c.ok {
			t.Errorf("ParseAPIAddr(%q, remote=%v) err = %v, want ok=%v", c.addr, c.remote, err, c.ok)
		}
	}
}
