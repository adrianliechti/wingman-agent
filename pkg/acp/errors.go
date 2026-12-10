package acp

import (
	"encoding/json"
	"fmt"
)

// Error codes of JSON-RPC 2.0 and ACP v2.
const (
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603
	// CodeRequestCancelled answers a request the peer cancelled with
	// $/cancel_request.
	CodeRequestCancelled = -32800
	// CodeAuthRequired answers a request that needs the user to log in first.
	CodeAuthRequired = -32000
	// CodeResourceNotFound is ACP's error for a resource an agent does not
	// have, such as a session never prompted or whose history is gone.
	CodeResourceNotFound = -32002
	// CodeUnsupportedProtocolVersion answers an initialize request that
	// offers no protocol version this side speaks.
	CodeUnsupportedProtocolVersion = -32022
)

// RequestError is a JSON-RPC error response. Data keeps the error's data as
// it was read, so a number keeps every digit.
type RequestError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RequestError) Error() string {
	if e == nil {
		return "<nil>"
	}
	type view RequestError
	if data, err := json.Marshal(view(*e)); err == nil {
		return string(data)
	}
	return fmt.Sprintf("code %d: %s", e.Code, e.Message)
}

// NewRequestError returns an error with data encoded as JSON. A nil data, or
// one that cannot be encoded, gives an error without data.
func NewRequestError(code int, message string, data any) *RequestError {
	e := &RequestError{Code: code, Message: message}
	if data != nil {
		if raw, err := json.Marshal(data); err == nil {
			e.Data = raw
		}
	}
	return e
}

func NewMethodNotFound(method string) *RequestError {
	return NewRequestError(CodeMethodNotFound, "Method not found", map[string]string{"method": method})
}

func NewInvalidParams(data any) *RequestError {
	return NewRequestError(CodeInvalidParams, "Invalid params", data)
}

func NewInternalError(data any) *RequestError {
	return NewRequestError(CodeInternalError, "Internal error", data)
}

func NewAuthRequired(data any) *RequestError {
	return NewRequestError(CodeAuthRequired, "Authentication required", data)
}

// SessionNotFound identifies a missing or inactive session on the wire.
func SessionNotFound(id SessionId) *RequestError {
	return NewRequestError(CodeResourceNotFound, "Resource not found", SessionNotFoundErrorData{SessionId: id})
}
