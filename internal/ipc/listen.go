package ipc

import (
	"fmt"
	"net"
	"net/netip"
)

// ParseAPIAddr validates an --api-addr value. Without allowRemote the host
// must be a loopback IP or "localhost". Returns host and port.
func ParseAPIAddr(addr string, allowRemote bool) (host, port string, err error) {
	host, port, err = net.SplitHostPort(addr)
	if err != nil {
		return "", "", fmt.Errorf("invalid API address %q (want host:port, e.g. 127.0.0.1:24124): %w", addr, err)
	}
	if p, perr := net.LookupPort("tcp", port); perr != nil || p == 0 {
		return "", "", fmt.Errorf("invalid API address %q: bad port", addr)
	}
	if !IsLoopbackHost(host) && !allowRemote {
		return "", "", fmt.Errorf("API address %q is not loopback; pass --api-allow-remote to expose the API beyond this machine", addr)
	}
	return host, port, nil
}

// IsLoopbackHost reports whether host is "localhost" or a loopback IP.
// An empty host (wildcard bind) is not loopback.
func IsLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}
