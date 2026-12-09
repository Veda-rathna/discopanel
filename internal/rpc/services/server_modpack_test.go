package services

import (
	"os"
	"path/filepath"
	"testing"

	storage "github.com/nickheyer/discopanel/internal/db"
)

func TestSplitCurseForgePageURL(t *testing.T) {
	cases := []struct{ in, base, ver string }{
		{"https://www.curseforge.com/minecraft/modpacks/atm9", "https://www.curseforge.com/minecraft/modpacks/atm9", ""},
		{"https://www.curseforge.com/minecraft/modpacks/atm9/files/123", "https://www.curseforge.com/minecraft/modpacks/atm9", "123"},
		{"https://www.curseforge.com/minecraft/modpacks/atm9/files/123/", "https://www.curseforge.com/minecraft/modpacks/atm9", "123"},
	}
	for _, c := range cases {
		b, v := splitCurseForgePageURL(c.in)
		if b != c.base || v != c.ver {
			t.Errorf("splitCurseForgePageURL(%q) = %q, %q; want %q, %q", c.in, b, v, c.base, c.ver)
		}
	}
}

func TestSplitModrinthProjectSpec(t *testing.T) {
	cases := []struct{ in, project, ver string }{
		{"AANobbMI", "AANobbMI", ""},
		{"AANobbMI:1.2.3", "AANobbMI", "1.2.3"},
		{"https://modrinth.com/modpack/foo/version/1.0", "https://modrinth.com/modpack/foo/version/1.0", ""},
		{"/data/pack.mrpack", "/data/pack.mrpack", ""},
	}
	for _, c := range cases {
		p, v := splitModrinthProjectSpec(c.in)
		if p != c.project || v != c.ver {
			t.Errorf("splitModrinthProjectSpec(%q) = %q, %q; want %q, %q", c.in, p, v, c.project, c.ver)
		}
	}
}

func TestNormalizeModpackVersion(t *testing.T) {
	for in, want := range map[string]string{"": "", "latest": "", "LATEST": "", " 42 ": "42"} {
		if got := normalizeModpackVersion(in); got != want {
			t.Errorf("normalizeModpackVersion(%q) = %q; want %q", in, got, want)
		}
	}
}

func TestInstalledModpackVersion(t *testing.T) {
	dir := t.TempDir()
	if v := installedModpackVersion(dir, "fuego"); v != "" {
		t.Fatalf("expected no version before install, got %q", v)
	}
	os.WriteFile(filepath.Join(dir, curseForgeManifestFile), []byte(`{"modId":1,"fileId":4248390}`), 0644)
	if v := installedModpackVersion(dir, "fuego"); v != "4248390" {
		t.Errorf("curseforge installed version = %q", v)
	}
	os.WriteFile(filepath.Join(dir, modrinthManifestFile), []byte(`{"projectSlug":"x","versionId":"abcd1234"}`), 0644)
	if v := installedModpackVersion(dir, "modrinth"); v != "abcd1234" {
		t.Errorf("modrinth installed version = %q", v)
	}
}

func TestApplyModpackConfig(t *testing.T) {
	server := &storage.Server{}
	cfg := &storage.ServerConfig{}
	cf := &storage.IndexedModpack{Indexer: "fuego", WebsiteURL: "https://www.curseforge.com/minecraft/modpacks/atm9"}

	applyModpackConfig(server, cfg, cf, "555")
	if *cfg.CFPageURL != "https://www.curseforge.com/minecraft/modpacks/atm9/files/555" || server.ModLoader != storage.ModLoaderAutoCurseForge {
		t.Errorf("pinned curseforge config wrong: %q %q", *cfg.CFPageURL, server.ModLoader)
	}
	if currentModpackVersion(server, cfg) != "555" {
		t.Errorf("currentModpackVersion = %q", currentModpackVersion(server, cfg))
	}
	applyModpackConfig(server, cfg, cf, "")
	if *cfg.CFPageURL != cf.WebsiteURL || currentModpackVersion(server, cfg) != "" {
		t.Errorf("latest curseforge config wrong: %q", *cfg.CFPageURL)
	}

	mr := &storage.IndexedModpack{Indexer: "modrinth", IndexerID: "AANobbMI"}
	applyModpackConfig(server, cfg, mr, "1.2.3")
	if *cfg.ModrinthModpack != "AANobbMI" || *cfg.ModrinthVersion != "1.2.3" || cfg.ModrinthModpackVersionType != nil {
		t.Errorf("pinned modrinth config wrong: %q %q", *cfg.ModrinthModpack, *cfg.ModrinthVersion)
	}
	applyModpackConfig(server, cfg, mr, "")
	if *cfg.ModrinthVersion != "" || cfg.ModrinthModpackVersionType == nil || currentModpackVersion(server, cfg) != "" {
		t.Errorf("latest modrinth config wrong")
	}
}
