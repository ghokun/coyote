package api

import (
	"strings"
	"testing"
)

func TestDecodeScenario(t *testing.T) {
	ok := `{"name":"n","rules":[{"when":{"exchange":"a"},"then":[{"publish":{"exchange":"b","delay":"10ms"}}]}],
		"expect":[{"name":"x","match":{"exchange":"b"},"within":"1s"}]}`
	if _, err := DecodeScenario([]byte(ok)); err != nil {
		t.Fatalf("valid scenario rejected: %v", err)
	}
	expect := func(e string) string { return `{"name":"n","expect":[` + e + `]}` }
	bad := map[string]string{
		"no name":             `{"expect":[{"name":"x","match":{"exchange":"a"}}]}`,
		"empty":               `{"name":"n"}`,
		"misspelled field":    expect(`{"name":"x","match":{"exchange":"a"},"neve":true}`),
		"trailing data":       expect(`{"name":"x","match":{"exchange":"a"}}`) + `{}`,
		"no exchange":         expect(`{"name":"x","match":{}}`),
		"two quantifiers":     expect(`{"name":"x","match":{"exchange":"a"},"never":true,"atLeast":1}`),
		"negative count":      expect(`{"name":"x","match":{"exchange":"a"},"exactly":-1}`),
		"bad within":          expect(`{"name":"x","match":{"exchange":"a"},"within":"soon"}`),
		"duplicate names":     expect(`{"name":"x","match":{"exchange":"a"}},{"name":"x","match":{"exchange":"a"}}`),
		"rule without action": `{"name":"n","rules":[{"when":{"exchange":"a"},"then":[]}]}`,
		"publish to nowhere":  `{"name":"n","rules":[{"when":{"exchange":"a"},"then":[{"publish":{}}]}]}`,
		"delay over a minute": `{"name":"n","rules":[{"when":{"exchange":"a"},"then":[{"publish":{"exchange":"b","delay":"2m"}}]}]}`,
	}
	for name, body := range bad {
		_, err := DecodeScenario([]byte(body))
		if !IsBadRequest(err) || !strings.Contains(err.Error(), "invalid scenario") {
			t.Errorf("%s: err = %v, want an invalid scenario error", name, err)
		}
	}
}
