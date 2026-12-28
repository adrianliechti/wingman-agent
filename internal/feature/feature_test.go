package feature

import "testing"

func TestBrowserLevels(t *testing.T) {
	for _, tc := range []struct {
		value    string
		tab, use bool
	}{
		{"", true, true}, {"on", true, true}, {" View ", true, false}, {"typo", true, false}, {"OFF", false, false}, {"0", false, false},
	} {
		t.Setenv("WINGMAN_BROWSER", tc.value)
		if tab, use := !Disabled(Browser), BrowserUse(); tab != tc.tab || use != tc.use {
			t.Errorf("WINGMAN_BROWSER=%q: tab %t, agent use %t", tc.value, tab, use)
		}
	}
}
