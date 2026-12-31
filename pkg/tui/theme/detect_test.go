package theme

import "testing"

func TestThemeSettingComesFirst(t *testing.T) {
	for _, tt := range []struct {
		setting, env string
		want         bool
	}{
		{"light", "15;0", true},
		{" DARK ", "0;15", false},
		{"auto", "0;15", true},
		{"", "15;0", false},
	} {
		t.Setenv("WINGMAN_THEME", tt.setting)
		t.Setenv("COLORFGBG", tt.env)
		if got := isLightBackground(); got != tt.want {
			t.Errorf("%q, %q: light = %t", tt.setting, tt.env, got)
		}
	}
}
