package config

import (
	"os"
	"path/filepath"
	"testing"
)

func chdirTemp(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	old, _ := os.Getwd()
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(old) })
	return dir
}

func TestDefaultsAreSafe(t *testing.T) {
	chdirTemp(t)
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Docker.StopTimeout < 60 {
		t.Errorf("stop timeout too short for modded servers: %d", cfg.Docker.StopTimeout)
	}
	if cfg.Docker.CleanupOrphans != "safe" {
		t.Errorf("orphan cleanup default: %q", cfg.Docker.CleanupOrphans)
	}
	if cfg.Proxy.Enabled {
		t.Error("proxy must be disabled by default")
	}
	if !filepath.IsAbs(cfg.Database.Path) || !filepath.IsAbs(cfg.Storage.DataDir) {
		t.Error("paths must be absolute")
	}
}

func TestHostDataPathFromLegacyEnv(t *testing.T) {
	chdirTemp(t)
	t.Setenv("DISCOPANEL_HOST_DATA_PATH", "/opt/discopanel/data/")
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Storage.HostDataPath != "/opt/discopanel/data" {
		t.Fatalf("host data path: %q", cfg.Storage.HostDataPath)
	}
}

func TestRejectsRelativeHostDataPath(t *testing.T) {
	chdirTemp(t)
	t.Setenv("DISCOPANEL_HOST_DATA_PATH", "data")
	if _, err := Load(""); err == nil {
		t.Fatal("relative host data path must be rejected")
	}
}

func TestRejectsUnknownCleanupMode(t *testing.T) {
	chdirTemp(t)
	t.Setenv("DISCOPANEL_DOCKER_CLEANUP_ORPHANS", "aggressive")
	if _, err := Load(""); err == nil {
		t.Fatal("unknown cleanup mode must be rejected")
	}
}

func TestConfigFlagAcceptsFilePath(t *testing.T) {
	dir := chdirTemp(t)
	sub := filepath.Join(dir, "etc")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(sub, "panel.yaml")
	if err := os.WriteFile(file, []byte("server:\n  port: \"9090\"\ndocker:\n  stop_timeout: 300\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(file)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Port != "9090" || cfg.Docker.StopTimeout != 300 {
		t.Fatalf("config file not used: port=%s stop=%d", cfg.Server.Port, cfg.Docker.StopTimeout)
	}
}
