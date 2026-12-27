package server

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"

	"github.com/adrianliechti/wingman-agent/server/ahp"
)

// DeviceHandler serves the user's other devices, whose connection already
// proves who they are. It needs neither a token nor a loopback host.
func (h *Host) DeviceHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ahp", h.serve)
	return mux
}

// ServeRemoteHost offers the AHP endpoint of another device's host to clients
// on this machine.
func ServeRemoteHost(ctx context.Context, port int, address string, transport http.RoundTripper) error {
	handler, err := remoteHostHandler(address, transport)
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

func remoteHostHandler(address string, transport http.RoundTripper) (http.Handler, error) {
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
		proxy.ServeHTTP(w, r)
	})
	return LocalHostOnly(mux), nil
}
