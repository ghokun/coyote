package ipc

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/ghokun/coyote/internal/api"
)

// NewToken returns a fresh random bearer token (256 bits, hex).
func NewToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// RequireBearer rejects every request that does not carry
// "Authorization: Bearer <token>" with 401 unauthorized, except the liveness
// probe GET /v1/healthz. The token is only ever read from the header: it is
// never accepted in the URL or query string, where it would leak into logs,
// history and Referer headers.
func RequireBearer(token string, next http.Handler) http.Handler {
	want := []byte(token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/healthz" {
			next.ServeHTTP(w, r)
			return
		}
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || len(want) == 0 || subtle.ConstantTimeCompare([]byte(got), want) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="coyote"`)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(api.ErrorEnvelope{Error: api.ErrorBody{
				Code: api.CodeUnauthorized, Message: "missing or invalid bearer token",
			}})
			return
		}
		next.ServeHTTP(w, r)
	})
}
