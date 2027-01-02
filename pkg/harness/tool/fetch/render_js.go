package fetch

import (
	"context"
	"errors"
	"net/url"

	"github.com/adrianliechti/wingman-agent/pkg/harness/tool"
)

// The page engine is left out of browser builds: it would be most of the
// download, and a browser lets a page read few other sites anyway.
func navigate(context.Context, *url.URL, *hostApprovals, pageView) (tool.Result, error) {
	return tool.Result{}, errors.New("fetch is not available in a browser")
}
