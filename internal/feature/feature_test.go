package feature

import "testing"

func TestLevels(t *testing.T) {
	for _, tc := range []struct {
		value      string
		tab, input bool
	}{
		{"", true, true}, {"on", true, true}, {" View ", true, false}, {"typo", true, false}, {"OFF", false, false}, {"0", false, false},
	} {
		t.Setenv("WINGMAN_BROWSER", tc.value)
		if tab, input := !Disabled(Browser), BrowserInput(); tab != tc.tab || input != tc.input {
			t.Errorf("WINGMAN_BROWSER=%q: tab %t, agent input %t", tc.value, tab, input)
		}
		t.Setenv("WINGMAN_COMPUTER", tc.value)
		if tab, input := !Disabled(Computer), ComputerInput(); tab != tc.tab || input != tc.input {
			t.Errorf("WINGMAN_COMPUTER=%q: tab %t, agent input %t", tc.value, tab, input)
		}
	}
}
