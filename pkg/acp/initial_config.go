package acp

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

// InitialSessionConfigOption sets one option before a session is exposed or
// replayed. Exactly one of ValueId and Boolean is set for a known value type.
type InitialSessionConfigOption struct {
	ConfigId SessionConfigId
	ValueId  *SessionConfigValueId
	Boolean  *bool
	Meta     Meta
	Other    json.RawMessage
}

func (o InitialSessionConfigOption) MarshalJSON() ([]byte, error) {
	switch {
	case o.ValueId != nil && o.Boolean != nil, o.Other != nil && (o.ValueId != nil || o.Boolean != nil):
		return nil, fmt.Errorf("acp: conflicting initial config values for %q", o.ConfigId)
	case o.ValueId != nil:
		return tagged("type", "id", struct {
			ConfigId SessionConfigId      `json:"configId"`
			Value    SessionConfigValueId `json:"value"`
			Meta     Meta                 `json:"_meta,omitempty"`
		}{o.ConfigId, *o.ValueId, o.Meta})
	case o.Boolean != nil:
		return tagged("type", "boolean", struct {
			ConfigId SessionConfigId `json:"configId"`
			Value    bool            `json:"value"`
			Meta     Meta            `json:"_meta,omitempty"`
		}{o.ConfigId, *o.Boolean, o.Meta})
	case len(o.Other) > 0:
		return o.Other, nil
	default:
		return nil, fmt.Errorf("acp: empty initial config value")
	}
}

func (o *InitialSessionConfigOption) UnmarshalJSON(data []byte) error {
	var v struct {
		ConfigId *SessionConfigId `json:"configId"`
		Type     *string          `json:"type"`
		Value    json.RawMessage  `json:"value"`
		Meta     Meta             `json:"_meta"`
	}
	if err := decodeParams(data, &v); err != nil {
		return err
	}
	if v.ConfigId == nil || v.Type == nil || v.Value == nil {
		return fmt.Errorf("acp: initial config requires configId, type and value")
	}
	*o = InitialSessionConfigOption{ConfigId: *v.ConfigId, Meta: v.Meta}
	switch *v.Type {
	case "id":
		if present(v.Value) {
			return json.Unmarshal(v.Value, &o.ValueId)
		}
	case "boolean":
		if present(v.Value) {
			return json.Unmarshal(v.Value, &o.Boolean)
		}
	default:
		o.Other = slices.Clone(data)
		return nil
	}
	return fmt.Errorf("acp: null initial value for %s", o.ConfigId)
}

// Check every entry before creating a session, even options that have
// disappeared from the model catalog since the client queried them.
func validateInitialConfig(options []InitialSessionConfigOption) error {
	seen := make(map[SessionConfigId]bool, len(options))
	for _, o := range options {
		if seen[o.ConfigId] {
			return NewInvalidParams(fmt.Sprintf("duplicate configId %q", o.ConfigId))
		}
		seen[o.ConfigId] = true
		if (o.ValueId == nil) == (o.Boolean == nil) || o.Other != nil {
			return NewInvalidParams(fmt.Sprintf("unsupported config value type for %q", o.ConfigId))
		}
	}
	return nil
}

func acceptsConfig(options []SessionConfigOption, request SetSessionConfigOptionRequest) bool {
	for _, config := range options {
		switch {
		case request.ValueId != nil && config.Select != nil && config.Select.ConfigId == request.ValueId.ConfigId:
			return slices.ContainsFunc(ConfigValues(config.Select.Options), func(choice SessionConfigSelectOption) bool {
				return choice.Value == request.ValueId.Value
			})
		case request.Boolean != nil && config.Boolean != nil && config.Boolean.ConfigId == request.Boolean.ConfigId:
			return true
		}
	}
	return false
}

// ApplyInitialConfig applies available values in order. A choice can change
// the valid values of the next option (e.g. selecting a model changes effort).
// The adapter calls this with the unpublished session before replaying it.
func ApplyInitialConfig(id SessionId, initial []InitialSessionConfigOption, options []SessionConfigOption, apply func(SetSessionConfigOptionRequest) (SetSessionConfigOptionResponse, error)) ([]SessionConfigOption, error) {
	if err := validateInitialConfig(initial); err != nil {
		return options, err
	}
	for _, o := range initial {
		var request SetSessionConfigOptionRequest
		if o.ValueId != nil {
			request.ValueId = &SetSessionConfigOptionValueId{SessionId: id, ConfigId: o.ConfigId, Value: *o.ValueId, Meta: o.Meta}
		} else {
			request.Boolean = &SetSessionConfigOptionBoolean{SessionId: id, ConfigId: o.ConfigId, Value: *o.Boolean, Meta: o.Meta}
		}
		if !acceptsConfig(options, request) {
			continue
		}
		result, err := apply(request)
		var invalid *RequestError
		if errors.As(err, &invalid) && invalid.Code == CodeInvalidParams {
			continue
		}
		if err != nil {
			return options, err
		}
		options = result.ConfigOptions
	}
	return options, nil
}
