package ipc_test

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/ghokun/coyote/internal/ipc"
)

// specRoutes extracts "METHOD /path" pairs from api/openapi.yaml without a
// YAML dependency: path items are indented two spaces, operations four.
func specRoutes(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile("../../api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	pathRe := regexp.MustCompile(`^  (/\S+):\s*$`)
	opRe := regexp.MustCompile(`^    (get|post|put|patch|delete):\s*$`)
	var routes []string
	var current string
	inPaths := false
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "paths:") {
			inPaths = true
			continue
		}
		if inPaths && line != "" && !strings.HasPrefix(line, " ") {
			break // next top-level key
		}
		if m := pathRe.FindStringSubmatch(line); m != nil {
			current = m[1]
		} else if m := opRe.FindStringSubmatch(line); m != nil && current != "" {
			routes = append(routes, strings.ToUpper(m[1])+" "+current)
		}
	}
	sort.Strings(routes)
	return routes
}

func TestRoutesMatchOpenAPI(t *testing.T) {
	got := ipc.Routes()
	sort.Strings(got)
	want := specRoutes(t)
	if len(want) == 0 {
		t.Fatal("no routes found in api/openapi.yaml")
	}
	in := func(list []string, s string) bool {
		for _, x := range list {
			if x == s {
				return true
			}
		}
		return false
	}
	for _, r := range got {
		if !in(want, r) {
			t.Errorf("route %q is registered but missing from api/openapi.yaml", r)
		}
	}
	for _, r := range want {
		if !in(got, r) {
			t.Errorf("route %q is in api/openapi.yaml but not registered", r)
		}
	}
}
