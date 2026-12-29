package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/adrianliechti/wingman-agent/pkg/settings"
	"github.com/adrianliechti/wingman-agent/server/ahp"
)

const maxFolders = 1000

func validToken(r *http.Request, token string) bool {
	return token == "" || subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("tkn")), []byte(token)) == 1
}

// Computer is what a host tells the user's other devices about itself.
type Computer struct {
	Platform string       `json:"platform"`
	Agents   []AgentEntry `json:"agents"`
}

type FolderEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// Folders lists one folder of a computer, for choosing where to work there.
type Folders struct {
	Path    string        `json:"path"`
	Parent  string        `json:"parent,omitempty"`
	Folders []FolderEntry `json:"folders"`
	Recent  []string      `json:"recent"`
}

// DeviceHandler serves the user's other devices, whose connection already
// proves who they are. It needs neither a token nor a loopback host.
func (h *Host) DeviceHandler() http.Handler {
	front := &Server{host: h, noBrowser: true}
	front.loadPreferences()
	return front.deviceHandler()
}

func (s *Server) deviceHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ahp", func(w http.ResponseWriter, r *http.Request) {
		serve := http.Handler(http.HandlerFunc(s.host.serve))
		if window := s.windowOf(requestInstance(r)); window != nil {
			serve = window.checkInstance(serve)
		}
		serve.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /api/computer", handleComputer)
	mux.HandleFunc("GET /api/computer/folders", s.handleFolders)
	mux.HandleFunc("POST /api/computer/folders", s.handleOpenFolder)
	for _, pattern := range []string{"/content", "/api/workspace", "/api/workspace/", "/api/v2/"} {
		mux.HandleFunc(pattern, s.routeProject)
	}
	// These act on the screen in front of this computer.
	mux.Handle("/api/workspace/reveal", http.NotFoundHandler())
	mux.Handle("/api/v2/chats/{chat}/browser", http.NotFoundHandler())
	mux.Handle("/api/v2/chats/{chat}/computer", http.NotFoundHandler())
	return mux
}

func handleComputer(w http.ResponseWriter, r *http.Request) {
	available, err := AvailableAgents()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, Computer{Platform: runtime.GOOS, Agents: available})
}

// folderPath resolves an absolute path, or one that starts at the home directory.
func folderPath(path string) (string, error) {
	path = filepath.FromSlash(path)
	if rest, ok := strings.CutPrefix(path, "~"); ok && (rest == "" || os.IsPathSeparator(rest[0])) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, rest)
	}
	if !filepath.IsAbs(path) {
		return "", ahp.InvalidParams("enter the whole path of the folder, or one that starts with ~")
	}
	return filepath.Clean(path), nil
}

func (s *Server) handleFolders(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("path")
	if name == "" {
		name = "~"
	}
	path, err := folderPath(name)
	if err != nil {
		http.Error(w, err.Error(), windowStatus(err))
		return
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		http.Error(w, err.Error(), windowStatus(err))
		return
	}
	result := Folders{Path: path, Folders: []FolderEntry{}, Recent: []string{}}
	if parent := filepath.Dir(path); parent != path {
		result.Parent = parent
	}
	for _, entry := range entries {
		full := filepath.Join(path, entry.Name())
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			if info, err := os.Stat(full); err != nil || !info.IsDir() {
				continue
			}
		} else if !entry.IsDir() {
			continue
		}
		if result.Folders = append(result.Folders, FolderEntry{Name: entry.Name(), Path: full}); len(result.Folders) == maxFolders {
			break
		}
	}
	if preferences, err := settings.Load(); err == nil {
		result.Recent = append(result.Recent, preferences.Workspaces...)
	}
	writeJSON(w, result)
}

// handleOpenFolder answers with the folder to work in: the one named, which
// joins the recent folders, or a new one for a session without a folder.
func (s *Server) handleOpenFolder(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&request); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	var path string
	var err error
	if request.Path == "" {
		path, err = NewSessionFolder()
	} else if path, err = folderPath(request.Path); err == nil {
		var info os.FileInfo
		if info, err = os.Stat(path); err == nil && !info.IsDir() {
			err = ahp.InvalidParams(path + " is not a folder")
		}
	}
	if err != nil {
		http.Error(w, err.Error(), windowStatus(err))
		return
	}
	if !IsSessionFolder(path) {
		_, _ = settings.Update(func(value *settings.Settings) { value.AddWorkspace(path) })
	}
	writeJSON(w, map[string]string{"path": canonicalPath(path)})
}

// deviceHeaders are what an answer of another device may set here. A device
// can be hostile, so it sets no cookie and no policy, and sends no redirect.
var deviceHeaders = []string{
	"Accept-Ranges", "Cache-Control", "Content-Disposition", "Content-Encoding", "Content-Length", "Content-Range", "Content-Type",
	"Etag", "Last-Modified", "Vary",
}

var upgradeHeaders = []string{"Connection", "Upgrade", "Sec-Websocket-Accept", "Sec-Websocket-Extensions", "Sec-Websocket-Protocol"}

// deviceProxy passes requests on to another device. The caller has checked
// the browser's origin, and rewrite sets what the device needs to know.
func deviceProxy(address string, transport http.RoundTripper, rewrite func(*http.Request)) (http.Handler, error) {
	target, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	proxy := &httputil.ReverseProxy{
		Transport:     transport,
		FlushInterval: -1,
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(target)
			for _, name := range []string{"Authorization", "Cookie", "Origin", "Referer"} {
				r.Out.Header.Del(name)
			}
			rewrite(r.Out)
		},
		ModifyResponse: func(r *http.Response) error {
			allowed := deviceHeaders
			if r.StatusCode == http.StatusSwitchingProtocols {
				allowed = upgradeHeaders
			} else if r.StatusCode >= 300 && r.StatusCode < 400 && r.StatusCode != http.StatusNotModified {
				return fmt.Errorf("the device answered %d", r.StatusCode)
			}
			for name := range r.Header {
				if !slices.Contains(allowed, name) {
					r.Header.Del(name)
				}
			}
			// Its files are shown here, but no page of it runs on this origin.
			r.Header.Set("Content-Security-Policy", "sandbox; default-src 'none'")
			r.Header.Set("X-Content-Type-Options", "nosniff")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			http.Error(w, err.Error(), http.StatusBadGateway)
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { proxy.ServeHTTP(finalResponse{w}, r) }), nil
}

// finalResponse drops informational answers, whose headers nothing has checked.
type finalResponse struct{ http.ResponseWriter }

func (w finalResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w finalResponse) WriteHeader(status int) {
	if status >= 200 || status == http.StatusSwitchingProtocols {
		w.ResponseWriter.WriteHeader(status)
	}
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
	proxy, err := deviceProxy(address, transport, func(r *http.Request) { r.URL.RawQuery = "" })
	if err != nil {
		return nil, err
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
