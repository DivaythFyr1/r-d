package maintenance

import "testing"

func TestIsNewer(t *testing.T) {
	cases := []struct {
		cur, latest string
		want        bool
	}{
		{"v1.9.0", "v1.10.0", true},
		{"v1.11.0", "v1.11.0", false},
		{"v1.11.0", "v1.10.9", false},
		{"v1.11", "v1.11.1", true},
		{"v1.11.0", "v2.0.0", true},
		{"v2.0.0", "v1.99.0", false},
		{"", "v1.0.0", false},
		{"dev", "v1.0.0", false},
		{"v1.0.0", "garbage", false},
	}
	for _, c := range cases {
		if got := isNewer(c.cur, c.latest); got != c.want {
			t.Errorf("isNewer(%q, %q) = %v, want %v", c.cur, c.latest, got, c.want)
		}
	}
}
