// Command serve hands out the web agent and passes its model requests on. The
// page never sees the address or the token of the model provider.
package main

import (
	"cmp"
	"compress/gzip"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	address := flag.String("listen", "127.0.0.1:8080", "address to listen on")
	dir := flag.String("dir", "dist", "directory that the build wrote")
	flag.Parse()
	if err := run(*address, *dir); err != nil {
		log.Fatal(err)
	}
}

func run(address, dir string) error {
	models, err := modelProxy(os.Getenv("WINGMAN_URL"), os.Getenv("WINGMAN_TOKEN"))
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dir, "agent.wasm")); err != nil {
		return fmt.Errorf("%w; run \"npm run build\" first", err)
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return err
	}
	log.Printf("open http://%s", listener.Addr())
	return http.Serve(listener, handler(dir, models))
}

func handler(dir string, models http.Handler) http.Handler {
	// Settings of the agent that the page may know.
	env := map[string]string{}
	for _, name := range []string{"WINGMAN_MODEL", "WINGMAN_EFFORT", "WINGMAN_MODEL_COMPLEX", "WINGMAN_MODEL_UTILITY"} {
		if value := os.Getenv(name); value != "" {
			env[name] = value
		}
	}
	mux := http.NewServeMux()
	mux.Handle("/v1/", sameOrigin(models))
	mux.HandleFunc("/config.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"env": env})
	})
	mux.Handle("/", compressed(http.FileServer(http.Dir(dir))))
	return localOnly(mux)
}

// localOnly refuses requests under another name, which a site can use to reach
// this computer's servers as if they were its own.
func localOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if name, _, err := net.SplitHostPort(host); err == nil {
			host = name
		}
		if ip := net.ParseIP(strings.Trim(host, "[]")); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			http.Error(w, "unknown host", http.StatusForbidden)
			return
		}
		// Replies of a model are shown as HTML: let them load nothing.
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; img-src 'self' data: blob:; connect-src 'self' https: http:; frame-ancestors 'none'")
		w.Header().Set("Cache-Control", "no-cache")
		next.ServeHTTP(w, r)
	})
}

// sameOrigin keeps other sites from spending the token.
func sameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if site := r.Header.Get("Sec-Fetch-Site"); site != "same-origin" {
			http.Error(w, "cross-origin request", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func modelProxy(address, token string) (http.Handler, error) {
	if address == "" {
		return nil, errors.New("set WINGMAN_URL to the address of the model provider, and WINGMAN_TOKEN to its token")
	}
	target, err := url.Parse(address)
	if err != nil {
		return nil, fmt.Errorf("WINGMAN_URL: %w", err)
	}
	if (target.Scheme != "https" && target.Scheme != "http") || target.Hostname() == "" {
		return nil, errors.New("WINGMAN_URL must be an absolute HTTP or HTTPS URL")
	}
	target.Path = strings.TrimSuffix(strings.TrimRight(target.Path, "/"), "/v1")
	return &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			for _, name := range []string{"Cookie", "Origin", "Referer"} {
				r.Out.Header.Del(name)
			}
			r.Out.Header.Set("Authorization", "Bearer "+cmp.Or(token, "-"))
		},
		FlushInterval: -1,
	}, nil
}

// compressed shrinks the agent to about a sixth on its way to the browser.
func compressed(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, ".wasm") || !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			next.ServeHTTP(w, r)
			return
		}
		r.Header.Del("Range")
		w.Header().Set("Content-Encoding", "gzip")
		out, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
		defer out.Close()
		next.ServeHTTP(gzipResponse{w, out}, r)
	})
}

type gzipResponse struct {
	http.ResponseWriter
	out io.Writer
}

func (r gzipResponse) WriteHeader(status int) {
	r.Header().Del("Content-Length")
	r.ResponseWriter.WriteHeader(status)
}

func (r gzipResponse) Write(p []byte) (int, error) { return r.out.Write(p) }
