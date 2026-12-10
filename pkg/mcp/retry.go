package mcp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"
)

var retryDelays = []time.Duration{250 * time.Millisecond, time.Second}

// retry repeats op after network failures and overload answers, which a server often recovers from in a second.
func retry(ctx context.Context, op func() error) error {
	err := op()
	for _, delay := range retryDelays {
		if err == nil || !transient(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(delay):
		}
		err = op()
	}
	return err
}

func transient(err error) bool {
	if _, ok := errors.AsType[statusError](err); ok {
		return true
	}
	_, ok := errors.AsType[*net.OpError](err)
	return ok
}

type statusError int

func (e statusError) Error() string {
	return fmt.Sprintf("HTTP %d %s", int(e), http.StatusText(int(e)))
}

// retryableStatus turns overload answers to POSTs into errors that keep the session and that retry recognizes.
type retryableStatus struct {
	base http.RoundTripper
}

func withRetryableStatus(client *http.Client) *http.Client {
	c := *client
	c.Transport = retryableStatus{base: client.Transport}
	return &c
}

func (t retryableStatus) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	resp, err := base.RoundTrip(req)
	if err != nil || req.Method != http.MethodPost {
		return resp, err
	}
	switch resp.StatusCode {
	case http.StatusRequestTimeout, http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		resp.Body.Close()
		return nil, statusError(resp.StatusCode)
	}
	return resp, nil
}
