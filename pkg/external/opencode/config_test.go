package opencode

import "testing"

func TestNativeOpenCodePreservesPermissionOrder(t *testing.T) {
	for _, test := range []struct{ input, want string }{
		{"", `{"browser":"deny"}`},
		{`{"browser":"allow","*":"ask","webfetch":"allow","bash":{"*":"deny","git *":"ask"}}`,
			`{"*":"ask","webfetch":"allow","bash":{"*":"deny","git *":"ask"},"browser":"deny"}`},
		{`{"foo*":"deny","foo":"ask","browser":{"*":"allow"}}`, `{"foo*":"deny","foo":"ask","browser":"deny"}`},
		{`{"broken"`, ""},
		{`"ask"`, ""},
	} {
		t.Setenv("OPENCODE_PERMISSION", test.input)
		if got := ACPEnv()["OPENCODE_PERMISSION"]; got != test.want {
			t.Errorf("permission for %q = %q, want %q", test.input, got, test.want)
		}
	}
}
