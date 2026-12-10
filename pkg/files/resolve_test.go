package files

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestResolveWithin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	root := t.TempDir()
	base := filepath.Join(root, "server")
	outside := filepath.Join(root, "secret")
	if err := os.MkdirAll(filepath.Join(base, "world"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "passwd"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// symlink inside the server dir pointing outside
	if err := os.Symlink(outside, filepath.Join(base, "escape")); err != nil {
		t.Fatal(err)
	}
	// symlink inside the server dir pointing inside
	if err := os.Symlink(filepath.Join(base, "world"), filepath.Join(base, "worldlink")); err != nil {
		t.Fatal(err)
	}
	// dangling symlink
	if err := os.Symlink(filepath.Join(root, "nope"), filepath.Join(base, "dangling")); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		rel string
		ok  bool
	}{
		{"", true},
		{"world", true},
		{"world/level.dat", true},     // does not exist yet: fine
		{"new/dir/file.txt", true},    // nested missing components
		{"../secret/passwd", false},   // lexical traversal
		{"world/../../secret", false}, // lexical traversal
		{"escape", false},             // symlink to outside
		{"escape/passwd", false},      // through symlink to outside
		{"escape/newfile", false},     // creating through symlink
		{"worldlink/level.dat", true}, // symlink that stays inside
		{"dangling", false},           // unknown target
		{"/etc/passwd", true},         // Join treats it as relative: base/etc/passwd
	}
	for _, c := range cases {
		_, err := ResolveWithin(base, c.rel)
		if (err == nil) != c.ok {
			t.Errorf("ResolveWithin(%q): err=%v, want ok=%v", c.rel, err, c.ok)
		}
	}
}

func TestResolveWithinMissingBase(t *testing.T) {
	base := filepath.Join(t.TempDir(), "not-created")
	p, err := ResolveWithin(base, "a/b")
	if err != nil || p != filepath.Join(base, "a/b") {
		t.Fatalf("got %q, %v", p, err)
	}
}
