package ipc

import (
	"encoding/json"
	"net"
	"net/http"

	"github.com/ghokun/coyote/internal/api"
)

// LoopbackHosts returns the Host header values a loopback listener on port
// accepts: 127.0.0.1:PORT, localhost:PORT and [::1]:PORT.
func LoopbackHosts(port string) []string {
	return []string{
		net.JoinHostPort("127.0.0.1", port),
		net.JoinHostPort("localhost", port),
		net.JoinHostPort("::1", port), // "[::1]:PORT"
	}
}

// RequireHost defends the TCP listener against DNS rebinding: a web page on
// attacker.example can make the browser resolve that name to 127.0.0.1, but
// the request still carries Host: attacker.example. Only the listed Host
// values are accepted (see LoopbackHosts).
func RequireHost(hosts []string, next http.Handler) http.Handler {
	allowed := make(map[string]bool, len(hosts))
	for _, h := range hosts {
		allowed[h] = true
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
