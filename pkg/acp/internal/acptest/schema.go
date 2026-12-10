package acptest

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
)

//go:embed testdata/v2-schema.json
var v2Schema []byte

var (
	resolvedV2Schemas       sync.Map
	resolvedStrictV2Schemas sync.Map
)

// ValidateV2 fails the test unless value, a decoded JSON value, is valid for
// the definition name of the protocol schema.
func ValidateV2(t *testing.T, name string, value any) {
	t.Helper()
	if err := CheckV2(name, value); err != nil {
		t.Fatal(err)
	}
}

// CheckV2 is ValidateV2 for callers that are not on the test's goroutine.
func CheckV2(name string, value any) error {
	return checkV2(&resolvedV2Schemas, name, value, false)
}

// ValidateV2Strict is ValidateV2 for a value that must also hold no member
// its definition does not declare. The protocol lets a peer ignore such a
// member, so the plain check accepts a misspelled one; this one is for the
// JSON an implementation writes itself. A variant the schema does not know
// may still hold anything.
func ValidateV2Strict(t *testing.T, name string, value any) {
	t.Helper()
	if err := CheckV2Strict(name, value); err != nil {
		t.Fatal(err)
	}
}

// CheckV2Strict is ValidateV2Strict for callers that are not on the test's
// goroutine.
func CheckV2Strict(name string, value any) error {
	return checkV2(&resolvedStrictV2Schemas, name, value, true)
}

func checkV2(cache *sync.Map, name string, value any, strict bool) error {
	resolved, ok := cache.Load(name)
	if !ok {
		r, err := resolveV2(name, strict)
		if err != nil {
			return err
		}
		resolved, _ = cache.LoadOrStore(name, r)
	}
	if err := resolved.(*jsonschema.Resolved).Validate(value); err != nil {
		return fmt.Errorf("invalid ACP v2 %s: %v\n%v", name, err, value)
	}
	return nil
}

func resolveV2(name string, strict bool) (*jsonschema.Resolved, error) {
	var document map[string]any
	if err := json.Unmarshal(v2Schema, &document); err != nil {
		return nil, err
	}
	defs, _ := document["$defs"].(map[string]any)
	if _, ok := defs[name]; !ok {
		return nil, fmt.Errorf("the ACP v2 schema has no definition %s", name)
	}
	// Most definitions refer to a few others. Resolving only those keeps a
	// test that checks many definitions fast.
	defs = reachable(defs, name)
	root := map[string]any{"$ref": "#/$defs/" + name, "$defs": defs}
	if strict {
		for key, def := range defs {
			defs[key] = strictSchema(def)
		}
		root["unevaluatedProperties"] = false
	}
	data, err := json.Marshal(root)
	if err != nil {
		return nil, err
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(data, &schema); err != nil {
		return nil, err
	}
	return schema.Resolve(nil)
}

// reachable returns the definition name and the ones it refers to, directly
// or through others.
func reachable(defs map[string]any, name string) map[string]any {
	kept := map[string]any{name: defs[name]}
	var visit func(node any)
	visit = func(node any) {
		switch node := node.(type) {
		case map[string]any:
			if ref, ok := node["$ref"].(string); ok {
				target := strings.TrimPrefix(ref, "#/$defs/")
				if def, known := defs[target]; known {
					if _, seen := kept[target]; !seen {
						kept[target] = def
						visit(def)
					}
				}
			}
			for _, child := range node {
				visit(child)
			}
		case []any:
			for _, child := range node {
				visit(child)
			}
		}
	}
	visit(defs[name])
	return kept
}

// strictSchema rewrites a decoded schema so that the value of every member
// and every item is closed: a member of it that none of its subschemas
// declares is refused.
func strictSchema(node any) any {
	schema, ok := node.(map[string]any)
	if node == true || ok && len(schema) == 0 {
		// A schema that accepts anything declares nothing. Say that it takes
		// every member, so that a closed value may still hold them.
		return map[string]any{"additionalProperties": true}
	}
	if !ok {
		return node
	}
	for key, value := range schema {
		switch value := value.(type) {
		case map[string]any:
			switch key {
			case "properties":
				for member, sub := range value {
					value[member] = closed(strictSchema(sub))
				}
			case "additionalProperties", "items":
				schema[key] = closed(strictSchema(value))
			case "not", "if", "then", "else", "propertyNames":
				schema[key] = strictSchema(value)
			}
		case []any:
			switch key {
			case "anyOf", "allOf", "oneOf":
				for i, sub := range value {
					value[i] = strictSchema(sub)
				}
			}
		}
	}
	return schema
}

func closed(schema any) any {
	return map[string]any{"allOf": []any{schema}, "unevaluatedProperties": false}
}
