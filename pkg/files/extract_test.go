package files

import (
	"archive/tar"
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func writeTar(t *testing.T, path string, entries []tar.Header, bodies map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tw := tar.NewWriter(f)
	for _, h := range entries {
		body := bodies[h.Name]
		h.Size = int64(len(body))
		if h.Typeflag != tar.TypeReg {
			h.Size = 0
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			if _, err := tw.Write([]byte(body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestExtractArchiveRejectsTraversal(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "evil.tar")
	writeTar(t, archive, []tar.Header{
		{Name: "ok.txt", Typeflag: tar.TypeReg, Mode: 0o644},
		{Name: "../escaped.txt", Typeflag: tar.TypeReg, Mode: 0o644},
	}, map[string]string{"ok.txt": "fine", "../escaped.txt": "pwned"})

	dest := filepath.Join(dir, "out")
	_, err := ExtractArchive(context.Background(), archive, dest, nil)
	if err == nil {
		t.Fatal("expected an error for a path traversal entry")
	}
	if _, err := os.Stat(filepath.Join(dir, "escaped.txt")); !os.IsNotExist(err) {
		t.Fatal("traversal entry was written outside the destination")
	}
}

func TestExtractArchiveSkipsSymlinksAndSanitisesModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix permissions")
	}
	dir := t.TempDir()
	archive := filepath.Join(dir, "links.tar")
	writeTar(t, archive, []tar.Header{
		{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc", Mode: 0o777},
		{Name: "suid.sh", Typeflag: tar.TypeReg, Mode: 0o4777},
		{Name: "data/world.dat", Typeflag: tar.TypeReg, Mode: 0o400},
	}, map[string]string{"suid.sh": "#!/bin/sh", "data/world.dat": "x"})

	dest := filepath.Join(dir, "out")
	n, err := ExtractArchive(context.Background(), archive, dest, nil)
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("expected 2 regular files, got %d", n)
	}
	if _, err := os.Lstat(filepath.Join(dest, "link")); !os.IsNotExist(err) {
		t.Fatal("symlink entry should not be created")
	}
	info, err := os.Stat(filepath.Join(dest, "suid.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSetuid != 0 || info.Mode().Perm()&0o002 != 0 {
		t.Fatalf("unsafe mode kept: %v", info.Mode())
	}
	info, err = os.Stat(filepath.Join(dest, "data/world.dat"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o600 != 0o600 {
		t.Fatalf("owner should be able to read/write: %v", info.Mode())
	}
}

func TestExtractArchiveRefusesWritingThroughExistingSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks")
	}
	dir := t.TempDir()
	outside := filepath.Join(dir, "outside")
	dest := filepath.Join(dir, "out")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dest, "mods")); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(dir, "a.zip")
	f, _ := os.Create(archive)
	zw := zip.NewWriter(f)
	w, _ := zw.Create("mods/evil.jar")
	w.Write([]byte("x"))
	zw.Close()
	f.Close()

	if _, err := ExtractArchive(context.Background(), archive, dest, nil); err == nil {
		t.Fatal("expected refusal to write through a symlink")
	}
	if _, err := os.Stat(filepath.Join(outside, "evil.jar")); !os.IsNotExist(err) {
		t.Fatal("file written outside destination via symlink")
	}
}
