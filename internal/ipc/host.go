package ipc

import (
	"encoding/json"
	"net"
	"net/http"

	"github.com/ghokun/coyote/internal/api"
)

// RequireHost defends the TCP listener against DNS rebinding: a web page on
// attacker.example can make the browser resolve that name to 127.0.0.1, but
// the request still carries Host: attacker.example. Only the literal loopback
// names with the listener's own port are accepted.
func RequireHost(port string, next http.Handler) http.Handler {
	allowed := map[string]bool{
		net.JoinHostPort("127.0.0.1", port): true,
		net.JoinHostPort("localhost", port): true,
		net.JoinHostPort("::1", port):       true, // "[::1]:PORT"
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowed[r.Host] {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(api.ErrorEnvelope{Error: api.ErrorBody{
				Code: api.CodeForbidden, Message: "host not allowed",
			}})
			return
		}
		next.ServeHTTP(w, r)
	})
}
