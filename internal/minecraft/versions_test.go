package minecraft

import "testing"

func TestFindMostRecentMinecraftVersion(t *testing.T) {
	cases := []struct {
		in   []string
		want string
	}{
		{[]string{"1.20.1", "Forge", "1.19.2"}, "1.20.1"},
		{[]string{"1.19.2", "1.20.1", "Server", "Client"}, "1.20.1"},
		{[]string{"1.9", "1.10"}, "1.10"},
		{[]string{"1.20", "1.20.1"}, "1.20.1"},
		{[]string{"NeoForge"}, "NeoForge"},
		{nil, ""},
	}
	for _, c := range cases {
		if got := FindMostRecentMinecraftVersion(c.in); got != c.want {
			t.Errorf("FindMostRecentMinecraftVersion(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}
