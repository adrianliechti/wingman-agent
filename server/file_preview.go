package server

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

const previewCookieName = "wingman_preview_root"
const designCookieName = "wingman_design_root"
const designPrefix = "/__design/"

type filePreviewServer struct {
	root   *os.Root
	secret []byte
	addr   *net.TCPAddr
	cancel context.CancelFunc
	done   chan struct{}
}

func newFilePreviewServer(root *os.Root) (*filePreviewServer, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, err
	}
	// The preview cookie must stay on the window's host, including ::1.
	listeners, err := listenLoopback(0)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := &filePreviewServer{
		root:   root,
		secret: secret,
		addr:   listeners[0].Addr().(*net.TCPAddr),
		cancel: cancel,
		done:   make(chan struct{}),
	}
	go func() {
		_ = serveLocal(p, listeners, ctx)
		close(p.done)
	}()
	return p, nil
}

func (p *filePreviewServer) URL() string {
	return "http://" + p.addr.String()
}

func (p *filePreviewServer) startURL(file, requestHost string, design bool) string {
	query := url.Values{
		"token": {hex.EncodeToString(p.secret)},
		"path":  {filepath.ToSlash(file)},
	}
	if design {
		query.Set("design", p.sign("design", "http://"+requestHost))
	}
	return p.origin(requestHost) + "/__start?" + query.Encode()
}

func (p *filePreviewServer) origin(requestHost string) string {
	host := requestHost
	if parsed, _, err := net.SplitHostPort(requestHost); err == nil {
		host = parsed
	}
	switch strings.ToLower(host) {
	case "localhost", "localhost.", "127.0.0.1", "::1":
	default:
		return p.URL()
	}
	return "http://" + net.JoinHostPort(strings.ToLower(host), strconv.Itoa(p.addr.Port))
}

func (p *filePreviewServer) Close() {
	p.cancel()
	<-p.done
}

func (p *filePreviewServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/__start" {
		p.handleStart(w, r)
		return
	}

	rootDir, requestPath, ok := p.previewRoot(r)
	if !ok {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	if design := r.URL.Query().Get("design"); design != "" && strings.HasPrefix(r.URL.Path, designPrefix) {
		p.handleDesign(w, design)
		return
	}

	requestPath = strings.ReplaceAll(requestPath, `\`, "/")
	relURL := strings.TrimPrefix(path.Clean("/"+requestPath), "/")
	if relURL == "" || relURL == "." {
		relURL = "index.html"
	}
	rel := filepath.Join(rootDir, filepath.FromSlash(relURL))
	info, err := p.root.Lstat(rel)
	if err != nil {
		http.Error(w, "file not found", http.StatusNotFound)
		return
	}
	if info.IsDir() {
		if !strings.HasSuffix(r.URL.Path, "/") {
			http.Redirect(w, r, r.URL.Path+"/", http.StatusPermanentRedirect)
			return
		}
		rel = filepath.Join(rel, "index.html")
		info, err = p.root.Lstat(rel)
		if err != nil {
			http.Error(w, "index file not found", http.StatusNotFound)
			return
		}
	}
	if !info.Mode().IsRegular() {
		http.Error(w, "not a regular file", http.StatusBadRequest)
		return
	}

	f, err := p.root.Open(rel)
	if err != nil {
		http.Error(w, "file not found", http.StatusNotFound)
		return
	}
	defer f.Close()

	p.setPreviewHeaders(w)
	name := filepath.Base(rel)
	if contentType := mime.TypeByExtension(strings.ToLower(filepath.Ext(name))); contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	http.ServeContent(w, r, name, info.ModTime(), f)
}

func (p *filePreviewServer) handleStart(w http.ResponseWriter, r *http.Request) {
	token, err := hex.DecodeString(r.URL.Query().Get("token"))
	if err != nil || subtle.ConstantTimeCompare(token, p.secret) != 1 {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	file, ok := previewWorkspaceRel(r.URL.Query().Get("path"))
	if !ok {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}
	info, err := p.root.Lstat(file)
	if err != nil || !info.Mode().IsRegular() {
		http.Error(w, "file not found", http.StatusNotFound)
		return
	}

	rootDir := filepath.ToSlash(filepath.Dir(file))
	cookieName, prefix := previewCookieName, "/"
	design := r.URL.Query().Get("design")
	if design != "" {
		cookieName, prefix = designCookieName, p.designPath(rootDir)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    p.sign("", rootDir),
		Path:     prefix,
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
	})
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	target := prefix + url.PathEscape(filepath.Base(file))
	if design != "" {
		target += "?" + url.Values{"design": {design}}.Encode()
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// designLoader shows the page its canvas sends, at the file's own address so
// that relative URLs work. A page from another origin must not run scripts here.
const designLoader = `<!doctype html><script>
addEventListener("message", function render(event) {
	if (event.source !== parent || event.origin !== %[1]s || typeof event.data?.html !== "string") return;
	removeEventListener("message", render);
	document.open();
	document.write(event.data.html);
	document.close();
});
parent.postMessage({ type: "load" }, %[1]s);
</script>`

func (p *filePreviewServer) handleDesign(w http.ResponseWriter, signed string) {
	origin, ok := p.verify("design", signed)
	if !ok {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	quoted, _ := json.Marshal(origin)
	p.setPreviewHeaders(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, designLoader, quoted)
}

// Opening a different preview must not redirect a running artboard's relative
// requests. Scope its cookie to a stable per-folder path on the preview origin.
func (p *filePreviewServer) designPath(rootDir string) string {
	return designPrefix + base64.RawURLEncoding.EncodeToString(p.signature("folder", rootDir)) + "/"
}

func (p *filePreviewServer) previewRoot(r *http.Request) (string, string, bool) {
	name, requestPath := previewCookieName, r.URL.Path
	if strings.HasPrefix(requestPath, designPrefix) {
		name = designCookieName
	}
	cookie, err := r.Cookie(name)
	if err != nil {
		return "", "", false
	}
	decoded, ok := p.verify("", cookie.Value)
	if !ok {
		return "", "", false
	}
	if name == designCookieName {
		requestPath, ok = strings.CutPrefix(requestPath, p.designPath(decoded))
		if !ok {
			return "", "", false
		}
	}
	root, ok := previewWorkspaceDirRel(decoded)
	return root, requestPath, ok
}

// The purpose keeps a value signed for one use from being accepted for another.
func (p *filePreviewServer) signature(purpose, encoded string) []byte {
	mac := hmac.New(sha256.New, p.secret)
	_, _ = mac.Write([]byte(purpose + "." + encoded))
	return mac.Sum(nil)
}

func (p *filePreviewServer) sign(purpose, value string) string {
	encoded := base64.RawURLEncoding.EncodeToString([]byte(value))
	return encoded + "." + hex.EncodeToString(p.signature(purpose, encoded))
}

func (p *filePreviewServer) verify(purpose, signed string) (string, bool) {
	encoded, signature, _ := strings.Cut(signed, ".")
	got, err := hex.DecodeString(signature)
	if err != nil || !hmac.Equal(got, p.signature(purpose, encoded)) {
		return "", false
	}
	value, err := base64.RawURLEncoding.DecodeString(encoded)
	return string(value), err == nil
}

func (p *filePreviewServer) setPreviewHeaders(w http.ResponseWriter) {
	// The preview has its own loopback origin, so scripts and local web APIs work
	// normally without granting access to Wingman's separate API origin.
	w.Header().Set("Content-Security-Policy", "default-src 'self' data: blob: http: https:; script-src 'self' 'unsafe-inline' 'unsafe-eval' data: blob: http: https:; style-src 'self' 'unsafe-inline' data: blob: http: https:; connect-src 'self' http: https: ws: wss:; worker-src 'none'; object-src 'none'; form-action 'none'; base-uri 'self'")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

func previewWorkspaceRel(value string) (string, bool) {
	if value == "" {
		return "", false
	}
	cleaned := path.Clean(value)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || path.IsAbs(cleaned) {
		return "", false
	}
	return filepath.FromSlash(cleaned), true
}

func previewWorkspaceDirRel(value string) (string, bool) {
	if value == "." {
		return ".", true
	}
	return previewWorkspaceRel(value)
}
