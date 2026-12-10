package acp

import (
	"encoding/json"
	"testing"
)

// Wingman's own metadata has to survive the trip to a client: the keys the
// adapters write are namespaced, and only those reach the wire.
func TestWingmanMetadataKeysReachTheWire(t *testing.T) {
	custom := "Other"
	request := RequestPermissionRequest{
		SessionId: "s",
		Title:     "Allow?",
		Options: []PermissionOption{{
			OptionId: "always", Name: "Always Allow", Kind: PermissionOptionKindAllowAlways,
			Meta: Meta{MetaKey("permission"): map[string]any{"version": 1}, "plain": true},
		}},
	}
	schema := ElicitationSchema{Type: ElicitationSchemaTypeObject, Properties: map[string]ElicitationPropertySchema{
		"answer_custom": {String: &ElicitationPropertySchemaString{Title: &custom, Meta: Meta{MetaKey("customAnswerFor"): "answer", "plain": true}}},
	}}

	for name, value := range map[string]any{"permission": request, "schema": schema} {
		raw, err := wire(value)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		data, err := json.Marshal(raw)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var metas []map[string]any
		var walk func(any)
		walk = func(v any) {
			switch v := v.(type) {
			case map[string]any:
				if meta, ok := v["_meta"].(map[string]any); ok {
					metas = append(metas, meta)
				}
				for _, child := range v {
					walk(child)
				}
			case []any:
				for _, child := range v {
					walk(child)
				}
			}
		}
		var decoded any
		if err := json.Unmarshal(data, &decoded); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		walk(decoded)
		if len(metas) != 1 {
			t.Fatalf("%s: _meta objects on the wire = %v in %s", name, metas, data)
		}
		if _, ok := metas[0]["plain"]; ok || len(metas[0]) != 1 {
			t.Fatalf("%s: _meta on the wire = %v", name, metas[0])
		}
	}
	if got := MetaKey("permission"); got != "wingman/permission" || !namespacedMetaKey(got) {
		t.Fatalf("MetaKey = %q, kept on the wire = %v", got, namespacedMetaKey(got))
	}
	// Other prefixes still need the reverse-DNS form.
	for key, kept := range map[string]bool{"com.example/name": true, "other/name": false, "wingman": false, "wingman/": false} {
		if namespacedMetaKey(key) != kept {
			t.Errorf("namespacedMetaKey(%q) = %v, want %v", key, !kept, kept)
		}
	}
}
