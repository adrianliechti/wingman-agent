package httpclient

import (
	"net/http"
	"sync"
)

// BrowserTransport keeps Scout's parallel page resources from opening an
// unbounded number of connections to one host. Only connections are pooled.
// Each browser keeps its own cookies and origin policy.
var BrowserTransport = sync.OnceValue(func() http.RoundTripper {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return http.DefaultTransport
	}
	tr := base.Clone()
	tr.MaxConnsPerHost = 6
	tr.MaxIdleConnsPerHost = 6
	return tr
})
