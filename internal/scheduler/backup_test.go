package scheduler

import (
	"archive/zip"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/nickheyer/discopanel/pkg/files"
)

func TestParseInGameCommand(t *testing.T) {
	cases := []struct {
		line        string
		player, cmd string
		ok          bool
	}{
		{"[12:00:00 INFO]: Steve issued server command: /backup", "Steve", "backup", true},
		{"[12:00:00 INFO]: Steve issued server command: /Backup now", "Steve", "backup", true},
		{"[12:00:00] [Server thread/INFO]: <Alex_2> !backup", "Alex_2", "backup", true},
		{"[12:00:00] [Server thread/INFO] [minecraft/MinecraftServer]: <Alex> !backup", "Alex", "backup", true},
		{"[12:00:00] [Server thread/INFO]: [Not Secure] <Alex> !backup", "Alex", "backup", true},
		{"\x1b[32m[12:00:00 INFO]: <.BedrockGuy> !backup\x1b[0m", ".BedrockGuy", "backup", true},
		// Chat that merely mentions the command is ignored
		{"[12:00:00] [Server thread/INFO]: <Alex> please !backup", "", "", false},
		{"[12:00:00] [Server thread/INFO]: <Alex> !backup now please", "", "", false},
		// A player cannot impersonate another player or a command log line through chat
		{"[12:00:00] [Server thread/INFO]: <Eve> <Bob> !backup", "", "", false},
		{"[12:00:00 INFO]: <Eve> ]: Bob issued server command: /backup", "", "", false},
		{"[12:00:00] [Server thread/INFO]: [Eve] Bob issued server command: /backup", "", "", false},
		{"[12:00:00] [Server thread/INFO]: Done (3.2s)! For help, type \"help\"", "", "", false},
	}
	for _, c := range cases {
		player, cmd, ok := parseInGameCommand(c.line)
		if ok != c.ok || player != c.player || cmd != c.cmd {
			t.Errorf("parseInGameCommand(%q) = (%q, %q, %v), want (%q, %q, %v)", c.line, player, cmd, ok, c.player, c.cmd, c.ok)
		}
	}
}

func TestParseBackupConfigDefaults(t *testing.T) {
	cfg, err := parseBackupConfig(`{"paths":["world"]}`)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Scope != backupScopeCustom {
		t.Errorf("legacy config with paths should use custom scope, got %q", cfg.Scope)
	}
	cfg, _ = parseBackupConfig(`{}`)
	if cfg.Scope != backupScopeWorld || cfg.InGame.Command != "backup" || cfg.InGame.Permission != ingamePermOps {
		t.Errorf("unexpected defaults: %+v", cfg)
	}
	cfg, _ = parseBackupConfig(`{"ingame":{"command":" /Save "}}`)
	if cfg.InGame.Command != "save" {
		t.Errorf("command should be normalised, got %q", cfg.InGame.Command)
	}
}

func TestValidateBackupConfig(t *testing.T) {
	valid := []string{
		``,
		`{"scope":"full","exclude":["logs/","*.log"]}`,
		`{"scope":"custom","paths":["world","config"]}`,
		`{"ingame":{"enabled":true,"permission":"list","players":["Steve"],"cooldown_secs":60}}`,
	}
	for _, v := range valid {
		if err := ValidateBackupConfig(v); err != nil {
			t.Errorf("ValidateBackupConfig(%s) unexpected error: %v", v, err)
		}
	}
	invalid := []string{
		`{"scope":"everything"}`,
		`{"scope":"custom","paths":[]}`,
		`{"scope":"custom","paths":["../etc"]}`,
		`{"exclude":["[bad"]}`,
		`{"max_backups":-1}`,
		`{"ingame":{"enabled":true,"permission":"list"}}`,
		`{"ingame":{"enabled":true,"command":"back up"}}`,
		`{"ingame":{"enabled":true,"permission":"admins"}}`,
	}
	for _, v := range invalid {
		if err := ValidateBackupConfig(v); err == nil {
			t.Errorf("ValidateBackupConfig(%s) expected an error", v)
		}
	}
}

func writeFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
}

func makeServerDir(t *testing.T) string {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "server.properties"))
	writeFile(t, filepath.Join(dir, "world", "level.dat"))
	writeFile(t, filepath.Join(dir, "world", "region", "r.0.0.mca"))
	writeFile(t, filepath.Join(dir, "world", "DIM-1", "region", "r.0.0.mca"))
	writeFile(t, filepath.Join(dir, "world_nether", "level.dat"))
	writeFile(t, filepath.Join(dir, "mods", "cool-mod.jar"))
	writeFile(t, filepath.Join(dir, "config", "cool-mod.toml"))
	writeFile(t, filepath.Join(dir, "logs", "latest.log"))
	writeFile(t, filepath.Join(dir, "debug.log"))
	return dir
}

func zipNames(t *testing.T, path string) []string {
	t.Helper()
	r, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var names []string
	for _, f := range r.File {
		if !f.FileInfo().IsDir() {
			names = append(names, f.Name)
		}
	}
	sort.Strings(names)
	return names
}

func TestFullBackupWithExcludes(t *testing.T) {
	dir := makeServerDir(t)
	paths, _, err := resolveBackupPaths(dir, backupScopeFull, nil)
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "b.zip")
	exclude := buildExcludeFunc([]string{"logs/", "*.log", "world/DIM-1"})
	if _, err := files.CreateZipArchiveFiltered(paths, dir, dest, true, exclude); err != nil {
		t.Fatal(err)
	}
	got := zipNames(t, dest)
	want := []string{
		"config/cool-mod.toml",
		"mods/cool-mod.jar",
		"server.properties",
		"world/level.dat",
		"world/region/r.0.0.mca",
		"world_nether/level.dat",
	}
	if len(got) != len(want) {
		t.Fatalf("archive contents = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("archive contents = %v, want %v", got, want)
		}
	}
	if _, err := os.Stat(dest + ".partial"); !os.IsNotExist(err) {
		t.Errorf("temporary .partial file should be gone after success")
	}
}

func TestWorldScopeIgnoresPaths(t *testing.T) {
	dir := makeServerDir(t)
	writeFile(t, filepath.Join(dir, "server.properties"))
	paths, _, err := resolveBackupPaths(dir, backupScopeWorld, []string{"mods"})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(paths)
	if len(paths) != 2 || paths[0] != "world" || paths[1] != "world_nether" {
		t.Errorf("world scope paths = %v", paths)
	}
}

func TestExcludeDirOnlyPattern(t *testing.T) {
	ex := buildExcludeFunc([]string{"cache/"})
	if !ex("cache", true) || ex("cache", false) || !ex("mods/cache", true) {
		t.Error("dir-only pattern should match folders named cache at any depth, not files")
	}
	if buildExcludeFunc([]string{" ", ""}) != nil {
		t.Error("blank patterns should produce no filter")
	}
}

func TestIsServerOperator(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "ops.json"), []byte(`[{"uuid":"x","name":"Steve","level":4}]`), 0644)
	if !isServerOperator(dir, "steve") {
		t.Error("Steve should be an operator (case-insensitive)")
	}
	if isServerOperator(dir, "Alex") || isServerOperator(t.TempDir(), "Steve") {
		t.Error("non-ops and missing ops.json should not grant access")
	}
}

func TestInGameCooldown(t *testing.T) {
	s := &Scheduler{ingameLastRun: map[string]time.Time{}}
	if wait := s.claimInGameCooldown("t1", 60); wait != 0 {
		t.Fatalf("first claim should succeed, got wait %v", wait)
	}
	if wait := s.claimInGameCooldown("t1", 60); wait <= 0 {
		t.Fatal("second claim inside cooldown should be refused")
	}
	s.releaseInGameCooldown("t1")
	if wait := s.claimInGameCooldown("t1", 60); wait != 0 {
		t.Fatal("claim after release should succeed")
	}
	if wait := s.claimInGameCooldown("t2", 0); wait != 0 {
		t.Fatal("no cooldown configured should always succeed")
	}
	if wait := s.claimInGameCooldown("t2", 0); wait != 0 {
		t.Fatal("no cooldown configured should always succeed")
	}
}
