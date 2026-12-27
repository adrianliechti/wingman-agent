package server

import (
	"context"
	"crypto/subtle"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"

	"github.com/adrianliechti/wingman-agent/server/ahp"
)

func validToken(r *http.Request, token string) bool {
	return token == "" || subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("tkn")), []byte(token)) == 1
}

// DeviceHandler serves the user's other devices, whose connection already
// proves who they are. It needs neither a token nor a loopback host.
func (h *Host) DeviceHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ahp", h.serve)
	return mux
}

// ServeRemoteHost offers the AHP endpoint of another device's host to clients
// on this machine, which must supply the token when one is set.
func ServeRemoteHost(ctx context.Context, port int, token, address string, transport http.RoundTripper) error {
	handler, err := remoteHostHandler(token, address, transport)
	if err != nil {
		return err
	}
	listeners, err := listenLocal(port, DefaultHostPort)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "AHP endpoint: ws://localhost:%d/ahp\n", listeners[0].Addr().(*net.TCPAddr).Port)
	return serveLocal(handler, listeners, ctx)
}

func remoteHostHandler(token, address string, transport http.RoundTripper) (http.Handler, error) {
	target, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	proxy := &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			// The origin is checked here, where the browser's host is known.
			r.Out.Header.Del("Origin")
			r.Out.Header.Del("Cookie")
			r.Out.URL.RawQuery = ""
		},
		// The other device may be hostile: no page or cookie of it on localhost.
		ModifyResponse: func(r *http.Response) error {
			if r.StatusCode != http.StatusSwitchingProtocols {
				return fmt.Errorf("the device answered %d", r.StatusCode)
			}
			r.Header.Del("Set-Cookie")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			http.Error(w, err.Error(), http.StatusBadGateway)
		},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ahp", func(w http.ResponseWriter, r *http.Request) {
		if !ahp.OriginAllowed(r) {
			http.Error(w, "origin not allowed", http.StatusForbidden)
			return
		}
		if !validToken(r, token) {
			http.Error(w, "connection token required", http.StatusUnauthorized)
			return
		}
		proxy.ServeHTTP(w, r)
	})
	return LocalHostOnly(mux), nil
}
