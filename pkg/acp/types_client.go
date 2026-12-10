package acp

import (
	"encoding/json"
	"fmt"
)

type PermissionOptionKind string

const (
	PermissionOptionKindAllowOnce    PermissionOptionKind = "allow_once"
	PermissionOptionKindAllowAlways  PermissionOptionKind = "allow_always"
	PermissionOptionKindRejectOnce   PermissionOptionKind = "reject_once"
	PermissionOptionKindRejectAlways PermissionOptionKind = "reject_always"
)

type PermissionOption struct {
	OptionId PermissionOptionId   `json:"optionId"`
	Name     string               `json:"name"`
	Kind     PermissionOptionKind `json:"kind"`
	Meta     Meta                 `json:"_meta,omitempty"`
}

// RequestPermissionRequest asks the user to decide something. Subject says
// what the decision is about, when it is a tool call or a command.
type RequestPermissionRequest struct {
	SessionId   SessionId                 `json:"sessionId"`
	Title       string                    `json:"title"`
	Description *string                   `json:"description,omitempty"`
	Subject     *RequestPermissionSubject `json:"subject,omitempty"`
	Options     []PermissionOption        `json:"options"`
	Meta        Meta                      `json:"_meta,omitempty"`
}

func (r RequestPermissionRequest) MarshalJSON() ([]byte, error) {
	type plain RequestPermissionRequest
	p := plain(r)
	p.Options = nonNil(p.Options)
	return json.Marshal(p)
}

type RequestPermissionSubject struct {
	ToolCall *ToolCallPermissionSubject
	Command  *CommandPermissionSubject
	Other    json.RawMessage
}

// ToolCallPermissionSubject carries the tool call the permission is for. The
// client stores it like any other tool call update.
type ToolCallPermissionSubject struct {
	ToolCall ToolCallUpdate `json:"toolCall"`
	Meta     Meta           `json:"_meta,omitempty"`
}

type CommandPermissionSubject struct {
	Command    string      `json:"command"`
	Cwd        string      `json:"cwd"`
	ToolCallId *ToolCallId `json:"toolCallId,omitempty"`
	TerminalId *TerminalId `json:"terminalId,omitempty"`
	Meta       Meta        `json:"_meta,omitempty"`
}

func (s RequestPermissionSubject) MarshalJSON() ([]byte, error) {
	switch {
	case s.ToolCall != nil:
		return tagged("type", "tool_call", s.ToolCall)
	case s.Command != nil:
		return tagged("type", "command", s.Command)
	case len(s.Other) > 0:
		return s.Other, nil
	}
	return nil, fmt.Errorf("acp: empty permission subject")
}

func (s *RequestPermissionSubject) UnmarshalJSON(data []byte) error {
	tag, err := tagOf(data, "type")
	if err != nil {
		return err
	}
	*s = RequestPermissionSubject{}
	switch tag {
	case "tool_call":
		s.ToolCall = &ToolCallPermissionSubject{}
		return json.Unmarshal(data, s.ToolCall)
	case "command":
		s.Command = &CommandPermissionSubject{}
		return json.Unmarshal(data, s.Command)
	}
	s.Other = append(json.RawMessage(nil), data...)
	return nil
}

type RequestPermissionResponse struct {
	Outcome RequestPermissionOutcome `json:"outcome"`
	Meta    Meta                     `json:"_meta,omitempty"`
}

// RequestPermissionOutcome is the user's decision, or Cancelled when the
// turn was cancelled before they made one.
type RequestPermissionOutcome struct {
	Cancelled *RequestPermissionOutcomeCancelled
	Selected  *RequestPermissionOutcomeSelected
	Other     json.RawMessage
}

type RequestPermissionOutcomeCancelled struct {
	Meta Meta `json:"_meta,omitempty"`
}

type RequestPermissionOutcomeSelected struct {
	OptionId PermissionOptionId `json:"optionId"`
	Meta     Meta               `json:"_meta,omitempty"`
}

func (o RequestPermissionOutcome) MarshalJSON() ([]byte, error) {
	switch {
	case o.Selected != nil:
		return tagged("outcome", "selected", o.Selected)
	case o.Cancelled != nil:
		return tagged("outcome", "cancelled", o.Cancelled)
	case len(o.Other) > 0:
		return o.Other, nil
	}
	return nil, fmt.Errorf("acp: empty permission outcome")
}

func (o *RequestPermissionOutcome) UnmarshalJSON(data []byte) error {
	tag, err := tagOf(data, "outcome")
	if err != nil {
		return err
	}
	*o = RequestPermissionOutcome{}
	switch tag {
	case "selected":
		o.Selected = &RequestPermissionOutcomeSelected{}
		return json.Unmarshal(data, o.Selected)
	case "cancelled":
		o.Cancelled = &RequestPermissionOutcomeCancelled{}
		return json.Unmarshal(data, o.Cancelled)
	}
	o.Other = append(json.RawMessage(nil), data...)
	return nil
}

// ElicitationSessionScope ties an elicitation to a session, and optionally
// to one of its tool calls.
type ElicitationSessionScope struct {
	SessionId  SessionId   `json:"sessionId"`
	ToolCallId *ToolCallId `json:"toolCallId,omitempty"`
}

// ElicitationRequestScope ties an elicitation to a request the client made,
// such as a login.
type ElicitationRequestScope struct {
	RequestId json.RawMessage `json:"requestId"`
}

// CreateElicitationRequest asks the user for input: through a form the
// client renders, or at a URL the user visits.
type CreateElicitationRequest struct {
	Form  *CreateElicitationForm
	Url   *CreateElicitationUrl
	Other json.RawMessage
}

// CreateElicitationForm sets exactly one of Session and Request.
type CreateElicitationForm struct {
	Message         string                   `json:"message"`
	RequestedSchema ElicitationSchema        `json:"requestedSchema"`
	Session         *ElicitationSessionScope `json:"-"`
	Request         *ElicitationRequestScope `json:"-"`
	Meta            Meta                     `json:"_meta,omitempty"`
}

// CreateElicitationUrl sets exactly one of Session and Request.
type CreateElicitationUrl struct {
	Message       string                   `json:"message"`
	ElicitationId ElicitationId            `json:"elicitationId"`
	Url           string                   `json:"url"`
	Session       *ElicitationSessionScope `json:"-"`
	Request       *ElicitationRequestScope `json:"-"`
	Meta          Meta                     `json:"_meta,omitempty"`
}

func (r CreateElicitationRequest) MarshalJSON() ([]byte, error) {
	var (
		data    []byte
		err     error
		session *ElicitationSessionScope
		request *ElicitationRequestScope
	)
	switch {
	case r.Form != nil:
		data, err = tagged("mode", "form", r.Form)
		session, request = r.Form.Session, r.Form.Request
	case r.Url != nil:
		data, err = tagged("mode", "url", r.Url)
		session, request = r.Url.Session, r.Url.Request
	case len(r.Other) > 0:
		return r.Other, nil
	default:
		return nil, fmt.Errorf("acp: empty elicitation request")
	}
	if err != nil {
		return nil, err
	}
	var scope any
	switch {
	case session != nil && request == nil:
		scope = session
	case request != nil && session == nil:
		scope = request
	default:
		return nil, fmt.Errorf("acp: an elicitation belongs to a session or to a request")
	}
	extra, err := json.Marshal(scope)
	if err != nil {
		return nil, err
	}
	// Both are non-empty objects: join their fields.
	return append(append(data[:len(data)-1], ','), extra[1:]...), nil
}

func (r *CreateElicitationRequest) UnmarshalJSON(data []byte) error {
	tag, err := tagOf(data, "mode")
	if err != nil {
		return err
	}
	*r = CreateElicitationRequest{}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	var session *ElicitationSessionScope
	var request *ElicitationRequestScope
	if _, ok := fields["sessionId"]; ok {
		session = &ElicitationSessionScope{}
		if err := json.Unmarshal(data, session); err != nil {
			return err
		}
	} else if _, ok := fields["requestId"]; ok {
		request = &ElicitationRequestScope{}
		if err := json.Unmarshal(data, request); err != nil {
			return err
		}
	}
	switch tag {
	case "form":
		r.Form = &CreateElicitationForm{Session: session, Request: request}
		return json.Unmarshal(data, r.Form)
	case "url":
		r.Url = &CreateElicitationUrl{Session: session, Request: request}
		return json.Unmarshal(data, r.Url)
	}
	r.Other = append(json.RawMessage(nil), data...)
	return nil
}

// SessionId returns the session the elicitation belongs to, or "" for one
// that belongs to a request.
func (r CreateElicitationRequest) SessionId() SessionId {
	var session *ElicitationSessionScope
	switch {
	case r.Form != nil:
		session = r.Form.Session
	case r.Url != nil:
		session = r.Url.Session
	}
	if session == nil {
		return ""
	}
	return session.SessionId
}

// CreateElicitationResponse is what the user did with an elicitation.
type CreateElicitationResponse struct {
	Accept  *CreateElicitationAccept
	Decline *CreateElicitationDecline
	Cancel  *CreateElicitationCancel
	Other   json.RawMessage
}

type CreateElicitationAccept struct {
	Content map[string]ElicitationContentValue `json:"content,omitempty"`
	Meta    Meta                               `json:"_meta,omitempty"`
}

type CreateElicitationDecline struct {
	Meta Meta `json:"_meta,omitempty"`
}

type CreateElicitationCancel struct {
	Meta Meta `json:"_meta,omitempty"`
}

func (r CreateElicitationResponse) MarshalJSON() ([]byte, error) {
	switch {
	case r.Accept != nil:
		return tagged("action", "accept", r.Accept)
	case r.Decline != nil:
		return tagged("action", "decline", r.Decline)
	case r.Cancel != nil:
		return tagged("action", "cancel", r.Cancel)
	case len(r.Other) > 0:
		return r.Other, nil
	}
	return nil, fmt.Errorf("acp: empty elicitation response")
}

func (r *CreateElicitationResponse) UnmarshalJSON(data []byte) error {
	tag, err := tagOf(data, "action")
	if err != nil {
		return err
	}
	*r = CreateElicitationResponse{}
	switch tag {
	case "accept":
		r.Accept = &CreateElicitationAccept{}
		return json.Unmarshal(data, r.Accept)
	case "decline":
		r.Decline = &CreateElicitationDecline{}
		return json.Unmarshal(data, r.Decline)
	case "cancel":
		r.Cancel = &CreateElicitationCancel{}
		return json.Unmarshal(data, r.Cancel)
	}
	r.Other = append(json.RawMessage(nil), data...)
	return nil
}

// CompleteElicitationNotification tells the client that a URL elicitation
// finished outside of it.
type CompleteElicitationNotification struct {
	ElicitationId ElicitationId `json:"elicitationId"`
	Meta          Meta          `json:"_meta,omitempty"`
}

type (
	ElicitationContentValueString      string
	ElicitationContentValueInteger     int64
	ElicitationContentValueNumber      float64
	ElicitationContentValueBoolean     bool
	ElicitationContentValueStringArray []string
)

// ElicitationContentValue is the value of one form field.
type ElicitationContentValue struct {
	String      *ElicitationContentValueString
	Integer     *ElicitationContentValueInteger
	Number      *ElicitationContentValueNumber
	Boolean     *ElicitationContentValueBoolean
	StringArray *ElicitationContentValueStringArray
}

func (v ElicitationContentValue) MarshalJSON() ([]byte, error) {
	switch {
	case v.String != nil:
		return json.Marshal(*v.String)
	case v.Integer != nil:
		return json.Marshal(*v.Integer)
	case v.Number != nil:
		return json.Marshal(*v.Number)
	case v.Boolean != nil:
		return json.Marshal(*v.Boolean)
	case v.StringArray != nil:
		return json.Marshal(nonNil([]string(*v.StringArray)))
	}
	return nil, fmt.Errorf("acp: empty elicitation value")
}

func (v *ElicitationContentValue) UnmarshalJSON(data []byte) error {
	*v = ElicitationContentValue{}
	var decoded any
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	switch value := decoded.(type) {
	case string:
		s := ElicitationContentValueString(value)
		v.String = &s
	case bool:
		b := ElicitationContentValueBoolean(value)
		v.Boolean = &b
	case float64:
		var integer int64
		if json.Unmarshal(data, &integer) == nil {
			i := ElicitationContentValueInteger(integer)
			v.Integer = &i
		} else {
			n := ElicitationContentValueNumber(value)
			v.Number = &n
		}
	case []any:
		var items []string
		if err := json.Unmarshal(data, &items); err != nil {
			return fmt.Errorf("acp: an elicitation array holds strings")
		}
		a := ElicitationContentValueStringArray(items)
		v.StringArray = &a
	default:
		return fmt.Errorf("acp: unsupported elicitation value %s", data)
	}
	return nil
}

func NewElicitationContentValueString(s string) ElicitationContentValue {
	v := ElicitationContentValueString(s)
	return ElicitationContentValue{String: &v}
}

func NewElicitationContentValueInteger(n int64) ElicitationContentValue {
	v := ElicitationContentValueInteger(n)
	return ElicitationContentValue{Integer: &v}
}

func NewElicitationContentValueNumber(f float64) ElicitationContentValue {
	v := ElicitationContentValueNumber(f)
	return ElicitationContentValue{Number: &v}
}

func NewElicitationContentValueBoolean(b bool) ElicitationContentValue {
	v := ElicitationContentValueBoolean(b)
	return ElicitationContentValue{Boolean: &v}
}

func NewElicitationContentValueStringArray(values ...string) ElicitationContentValue {
	v := ElicitationContentValueStringArray(values)
	return ElicitationContentValue{StringArray: &v}
}

type ElicitationSchemaType string

const ElicitationSchemaTypeObject ElicitationSchemaType = "object"

// ElicitationSchema is the form of a form elicitation: a flat object of
// primitive fields.
type ElicitationSchema struct {
	Type        ElicitationSchemaType                `json:"type"`
	Title       *string                              `json:"title,omitempty"`
	Properties  map[string]ElicitationPropertySchema `json:"properties"`
	Required    []string                             `json:"required,omitempty"`
	Description *string                              `json:"description,omitempty"`
	Meta        Meta                                 `json:"_meta,omitempty"`
}

func (s ElicitationSchema) MarshalJSON() ([]byte, error) {
	type plain ElicitationSchema
	p := plain(s)
	if p.Type == "" {
		p.Type = ElicitationSchemaTypeObject
	}
	if p.Properties == nil {
		p.Properties = map[string]ElicitationPropertySchema{}
	}
	return json.Marshal(p)
}

type ElicitationPropertySchema struct {
	String  *ElicitationPropertySchemaString
	Number  *ElicitationPropertySchemaNumber
	Integer *ElicitationPropertySchemaInteger
	Boolean *ElicitationPropertySchemaBoolean
	Array   *ElicitationPropertySchemaArray
	Other   json.RawMessage
}

type StringFormat string

const (
	StringFormatEmail    StringFormat = "email"
	StringFormatUri      StringFormat = "uri"
	StringFormatDate     StringFormat = "date"
	StringFormatDateTime StringFormat = "date-time"
)

type EnumOption struct {
	Const       string  `json:"const"`
	Title       string  `json:"title"`
	Description *string `json:"description,omitempty"`
	Meta        Meta    `json:"_meta,omitempty"`
}

type ElicitationPropertySchemaString struct {
	Title       *string       `json:"title,omitempty"`
	Description *string       `json:"description,omitempty"`
	MinLength   *int64        `json:"minLength,omitempty"`
	MaxLength   *int64        `json:"maxLength,omitempty"`
	Format      *StringFormat `json:"format,omitempty"`
	Default     *string       `json:"default,omitempty"`
	Enum        []string      `json:"enum,omitempty"`
	OneOf       []EnumOption  `json:"oneOf,omitempty"`
	Meta        Meta          `json:"_meta,omitempty"`
}

type ElicitationPropertySchemaNumber struct {
	Title       *string  `json:"title,omitempty"`
	Description *string  `json:"description,omitempty"`
	Minimum     *float64 `json:"minimum,omitempty"`
	Maximum     *float64 `json:"maximum,omitempty"`
	Default     *float64 `json:"default,omitempty"`
	Meta        Meta     `json:"_meta,omitempty"`
}

type ElicitationPropertySchemaInteger struct {
	Title       *string `json:"title,omitempty"`
	Description *string `json:"description,omitempty"`
	Minimum     *int64  `json:"minimum,omitempty"`
	Maximum     *int64  `json:"maximum,omitempty"`
	Default     *int64  `json:"default,omitempty"`
	Meta        Meta    `json:"_meta,omitempty"`
}

type ElicitationPropertySchemaBoolean struct {
	Title       *string `json:"title,omitempty"`
	Description *string `json:"description,omitempty"`
	Default     *bool   `json:"default,omitempty"`
	Meta        Meta    `json:"_meta,omitempty"`
}

type ElicitationPropertySchemaArray struct {
	Title       *string          `json:"title,omitempty"`
	Description *string          `json:"description,omitempty"`
	MinItems    *int64           `json:"minItems,omitempty"`
	MaxItems    *int64           `json:"maxItems,omitempty"`
	Items       MultiSelectItems `json:"items"`
	Default     []string         `json:"default,omitempty"`
	Meta        Meta             `json:"_meta,omitempty"`
}

func (s ElicitationPropertySchema) MarshalJSON() ([]byte, error) {
	switch {
	case s.String != nil:
		return tagged("type", "string", s.String)
	case s.Number != nil:
		return tagged("type", "number", s.Number)
	case s.Integer != nil:
		return tagged("type", "integer", s.Integer)
	case s.Boolean != nil:
		return tagged("type", "boolean", s.Boolean)
	case s.Array != nil:
		return tagged("type", "array", s.Array)
	case len(s.Other) > 0:
		return s.Other, nil
	}
	return nil, fmt.Errorf("acp: empty elicitation property")
}

func (s *ElicitationPropertySchema) UnmarshalJSON(data []byte) error {
	tag, err := tagOf(data, "type")
	if err != nil {
		return err
	}
	*s = ElicitationPropertySchema{}
	switch tag {
	case "string":
		s.String = &ElicitationPropertySchemaString{}
		return json.Unmarshal(data, s.String)
	case "number":
		s.Number = &ElicitationPropertySchemaNumber{}
		return json.Unmarshal(data, s.Number)
	case "integer":
		s.Integer = &ElicitationPropertySchemaInteger{}
		return json.Unmarshal(data, s.Integer)
	case "boolean":
		s.Boolean = &ElicitationPropertySchemaBoolean{}
		return json.Unmarshal(data, s.Boolean)
	case "array":
		s.Array = &ElicitationPropertySchemaArray{}
		return json.Unmarshal(data, s.Array)
	}
	s.Other = append(json.RawMessage(nil), data...)
	return nil
}

// MultiSelectItems lists the values of a multi-select field: plain strings,
// or values with titles.
type MultiSelectItems struct {
	String *StringMultiSelectItems
	Titled *TitledMultiSelectItems
	Other  json.RawMessage
}

type StringMultiSelectItems struct {
	Enum []string `json:"enum"`
	Meta Meta     `json:"_meta,omitempty"`
}

type TitledMultiSelectItems struct {
	AnyOf []EnumOption `json:"anyOf"`
	Meta  Meta         `json:"_meta,omitempty"`
}

func (i MultiSelectItems) MarshalJSON() ([]byte, error) {
	switch {
	case i.String != nil:
		v := *i.String
		v.Enum = nonNil(v.Enum)
		return tagged("type", "string", v)
	case i.Titled != nil:
		v := *i.Titled
		v.AnyOf = nonNil(v.AnyOf)
		return json.Marshal(v)
	case len(i.Other) > 0:
		return i.Other, nil
	}
	return nil, fmt.Errorf("acp: empty multi-select items")
}

func (i *MultiSelectItems) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	*i = MultiSelectItems{}
	if _, ok := fields["anyOf"]; ok {
		i.Titled = &TitledMultiSelectItems{}
		return json.Unmarshal(data, i.Titled)
	}
	if string(fields["type"]) == `"string"` {
		i.String = &StringMultiSelectItems{}
		return json.Unmarshal(data, i.String)
	}
	i.Other = append(json.RawMessage(nil), data...)
	return nil
}
