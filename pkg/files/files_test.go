package files

import "testing"

func TestIsWithinDir(t *testing.T) {
	cases := []struct {
		base, target string
		want         bool
	}{
		{"/data/s1", "/data/s1", true},
		{"/data/s1", "/data/s1/world/level.dat", true},
		{"/data/s1", "/data/s10/secret", false},
		{"/data/s1", "/data/s1/../s2", false},
		{"/data/s1", "/data", false},
		{"/data/s1", "/data/s1/..foo", true},
	}
	for _, c := range cases {
		if got := IsWithinDir(c.base, c.target); got != c.want {
			t.Errorf("IsWithinDir(%q, %q) = %v, want %v", c.base, c.target, got, c.want)
		}
	}
}
