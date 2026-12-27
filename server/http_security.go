package server

import (
	"net"
	"net/http"
	"strings"
)

// LocalHostOnly guards the unauthenticated HTTP entry points, which only serve
// literal loopback hosts. Same-origin checks do not prevent DNS rebinding: the
// browser's origin can still match a hostile Host after its DNS starts
// resolving to loopback.
func LocalHostOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackHost(r.Host) {
			http.Error(w, "unrecognized workspace host", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isLoopbackHost(hostport string) bool {
	host := hostport
	if value, _, err := net.SplitHostPort(hostport); err == nil {
		host = value
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}
