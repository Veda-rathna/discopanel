package docker

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	models "github.com/nickheyer/discopanel/internal/db"
)

func TestTranslateToHostPath(t *testing.T) {
	t.Setenv("DISCOPANEL_DATA_DIR", "")
	t.Setenv("DISCOPANEL_HOST_DATA_PATH", "")

	// Running on the host (or same-path bind mount): unchanged
	ConfigurePathMapping("/opt/discopanel/data", "")
	if got, ok := translateToHostPath("/opt/discopanel/data/servers/a"); got != "/opt/discopanel/data/servers/a" || !ok {
		t.Fatalf("identity mapping: %q %v", got, ok)
	}

	// Panel in a container with /app/data -> /srv/dp/data on the host
	ConfigurePathMapping("/app/data", "/srv/dp/data")
	if got, ok := translateToHostPath("/app/data/servers/a_1"); got != "/srv/dp/data/servers/a_1" || !ok {
		t.Fatalf("mapped: %q %v", got, ok)
	}
	if got, ok := translateToHostPath("/app/data"); got != "/srv/dp/data" || !ok {
		t.Fatalf("root: %q %v", got, ok)
	}
	// A path outside the data dir cannot be translated: flagged, returned as-is
	if got, ok := translateToHostPath("/opt/discopanel/data/servers/old"); got != "/opt/discopanel/data/servers/old" || ok {
		t.Fatalf("outside: %q %v", got, ok)
	}
	// Prefix confusion: /app/data2 is not inside /app/data
	if _, ok := translateToHostPath("/app/data2/x"); ok {
		t.Fatal("prefix confusion")
	}

	// Legacy env var wins for translation (older releases read it directly)
	t.Setenv("DISCOPANEL_DATA_DIR", "/legacy/data")
	if warn := ConfigurePathMapping("/app/data", "/srv/dp/data"); warn == "" {
		t.Fatal("expected a warning when DISCOPANEL_DATA_DIR differs from storage.data_dir")
	}
	if got, _ := translateToHostPath("/legacy/data/servers/a"); got != "/srv/dp/data/servers/a" {
		t.Fatalf("legacy env: %q", got)
	}
	ConfigurePathMapping("", "")
}

func TestEnsureServerDataDirRefusesMissingWorld(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()

	// A new server (never started): directory is created
	fresh := &models.Server{ID: "a", DataPath: filepath.Join(dir, "servers", "a")}
	if err := ensureServerDataDir(fresh); err != nil {
		t.Fatalf("new server: %v", err)
	}
	if _, err := os.Stat(fresh.DataPath); err != nil {
		t.Fatal("directory not created for new server")
	}

	// A server that has run before but whose directory vanished (unmounted
	// disk, wrong data dir): refuse instead of starting with an empty world
	ran := &models.Server{ID: "b", DataPath: filepath.Join(dir, "servers", "b"), LastStarted: &now}
	if err := ensureServerDataDir(ran); err == nil {
		t.Fatal("expected refusal for a missing data directory of a server that has run")
	}
	if _, err := os.Stat(ran.DataPath); !os.IsNotExist(err) {
		t.Fatal("must not create an empty directory for a server that has run")
	}
}
