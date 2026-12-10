package db

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/nickheyer/discopanel/internal/config"
)

// The fixture was produced by the UPSTREAM code at commit ba7eb27 (the base
// of this fork) with representative data, so these tests exercise a real
// upgrade from the schema a production install is running today.
const upstreamFixture = "testdata/upstream-ba7eb27.db"

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

func openStore(t *testing.T, path string) *Store {
	t.Helper()
	cfg := &config.Config{}
	cfg.Database.Path = path
	cfg.Database.AutoMigrate = true
	store, err := NewSQLiteStore(cfg)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	return store
}

func preMigrateBackups(t *testing.T, dir string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, "*.pre-migrate-*.bak"))
	if err != nil {
		t.Fatal(err)
	}
	return matches
}

func TestUpgradeFromUpstreamPreservesData(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "discopanel.db")
	copyFile(t, upstreamFixture, dbPath)

	// A legacy backup left by older versions must never be overwritten
	legacy := dbPath + ".pre-migrate.bak"
	if err := os.WriteFile(legacy, []byte("legacy backup sentinel"), 0o600); err != nil {
		t.Fatal(err)
	}

	store := openStore(t, dbPath)
	ctx := context.Background()

	// Users, password hashes, roles
	users, err := store.ListUsers(ctx)
	if err != nil || len(users) != 2 {
		t.Fatalf("users: %v %d", err, len(users))
	}
	admin, err := store.GetUser(ctx, "user-admin")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(admin.PasswordHash, "$2") {
		t.Fatalf("password hash not preserved: %q", admin.PasswordHash)
	}
	roles, err := store.GetUserRoleNames(ctx, "user-admin")
	if err != nil || len(roles) != 1 || roles[0] != "admin" {
		t.Fatalf("admin roles: %v %v", roles, err)
	}
	opRoles, _ := store.GetUserRoleNames(ctx, "user-op")
	if len(opRoles) != 1 || opRoles[0] != "user" {
		t.Fatalf("operator roles changed: %v", opRoles)
	}

	// Sessions, API tokens, JWT secret
	if _, err := store.GetSession(ctx, "session-token-fixture"); err != nil {
		t.Fatalf("session lost: %v", err)
	}
	if _, err := store.GetAPITokenByHash(ctx, "fixturehash"); err != nil {
		t.Fatalf("api token lost: %v", err)
	}
	if v, err := store.GetSystemSetting(ctx, "jwt_secret"); err != nil || !strings.HasPrefix(v, "0011") {
		t.Fatalf("jwt secret changed: %q %v", v, err)
	}

	// Servers: IDs, container IDs and data paths must be untouched
	srv, err := store.GetServer(ctx, "srv-project-infinity")
	if err != nil {
		t.Fatal(err)
	}
	if srv.ContainerID != "c0ffee0000000000000000000000000000000000000000000000000000000000" ||
		srv.DataPath != "/opt/discopanel/data/servers/project_infinity_srv-project-infinity" ||
		srv.Memory != 8192 || !srv.AutoStart || srv.ProxyHostname != "pi.example.invalid" {
		t.Fatalf("server record changed: %+v", srv)
	}
	if srv.ModpackID != "" || srv.DisableModpackAutoUpdate {
		t.Fatalf("new columns must default to empty/false: %+v", srv)
	}
	scfg, err := store.GetServerConfig(ctx, srv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if scfg.RCONPassword == nil || *scfg.RCONPassword != "fixture-rcon-password" || scfg.JVMOpts == nil || *scfg.JVMOpts != "-XX:+UseG1GC" {
		t.Fatalf("server config changed: rcon=%v jvm=%v", scfg.RCONPassword, scfg.JVMOpts)
	}
	mods, _ := store.ListServerMods(ctx, srv.ID)
	if len(mods) != 1 {
		t.Fatalf("mods: %d", len(mods))
	}
	tasks, _ := store.ListScheduledTasks(ctx, srv.ID)
	if len(tasks) != 1 || tasks[0].CronExpr != "0 4 * * *" {
		t.Fatalf("scheduled tasks changed: %+v", tasks)
	}

	// Proxy stays disabled
	pc, isNew, err := store.GetProxyConfig(ctx)
	if err != nil || isNew || pc.Enabled {
		t.Fatalf("proxy config: %+v new=%v err=%v", pc, isNew, err)
	}
	listeners, _ := store.GetProxyListeners(ctx)
	if len(listeners) != 1 || listeners[0].Port != 25565 {
		t.Fatalf("listeners: %+v", listeners)
	}

	// A timestamped backup was taken, and the legacy one is untouched
	backups := preMigrateBackups(t, dir)
	if len(backups) != 1 {
		t.Fatalf("expected exactly one new pre-migration backup, got %v", backups)
	}
	if b, _ := os.ReadFile(legacy); string(b) != "legacy backup sentinel" {
		t.Fatal("legacy backup was modified")
	}
	// The backup is a readable database with the original data
	copyFile(t, backups[0], filepath.Join(dir, "verify.db"))
	vcfg := &config.Config{}
	vcfg.Database.Path = filepath.Join(dir, "verify.db")
	vstore, err := NewSQLiteStore(vcfg) // no auto-migrate: read as-is
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := vstore.CountUsers(ctx); n != 2 {
		t.Fatalf("backup is missing users: %d", n)
	}
	vstore.Close()

	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	// Restarting with the same binary must not take another backup
	store2 := openStore(t, dbPath)
	store2.Close()
	if got := preMigrateBackups(t, dir); len(got) != 1 {
		t.Fatalf("restart created another backup: %v", got)
	}
}

func TestUpdateServerDoesNotResurrectDeletedServer(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "discopanel.db")
	copyFile(t, upstreamFixture, dbPath)
	store := openStore(t, dbPath)
	defer store.Close()
	ctx := context.Background()

	srv, err := store.GetServer(ctx, "srv-project-infinity")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteServer(ctx, srv.ID); err != nil {
		t.Fatal(err)
	}
	srv.Status = StatusRunning
	if err := store.UpdateServer(ctx, srv); !errors.Is(err, ErrServerNotFound) {
		t.Fatalf("expected ErrServerNotFound, got %v", err)
	}
	if err := store.UpdateServerStatus(ctx, srv.ID, StatusRunning); !errors.Is(err, ErrServerNotFound) {
		t.Fatalf("expected ErrServerNotFound from status update, got %v", err)
	}
	if _, err := store.GetServer(ctx, srv.ID); !errors.Is(err, ErrServerNotFound) {
		t.Fatalf("deleted server came back: %v", err)
	}
}

func TestStatusUpdateKeepsConcurrentEdits(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "discopanel.db")
	copyFile(t, upstreamFixture, dbPath)
	store := openStore(t, dbPath)
	defer store.Close()
	ctx := context.Background()

	// The status monitor read the server earlier...
	stale, _ := store.GetServer(ctx, "srv-project-infinity")
	// ...an administrator changes the memory in the meantime...
	fresh, _ := store.GetServer(ctx, "srv-project-infinity")
	fresh.Memory = 12288
	if err := store.UpdateServer(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	// ...and the monitor records a status change.
	if err := store.UpdateServerStatus(ctx, stale.ID, StatusRunning); err != nil {
		t.Fatal(err)
	}
	got, _ := store.GetServer(ctx, stale.ID)
	if got.Memory != 12288 || got.Status != StatusRunning {
		t.Fatalf("lost update: memory=%d status=%s", got.Memory, got.Status)
	}
}

func TestConcurrentWritesDoNotFailWithBusy(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "discopanel.db")
	copyFile(t, upstreamFixture, dbPath)
	store := openStore(t, dbPath)
	defer store.Close()
	ctx := context.Background()

	var wg sync.WaitGroup
	errs := make(chan error, 200)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				status := StatusRunning
				if (i+j)%2 == 0 {
					status = StatusStopped
				}
				if err := store.UpdateServerStatus(ctx, "srv-project-infinity", status); err != nil {
					errs <- err
				}
				if err := store.SetSystemSetting(ctx, "load-test", "x"); err != nil {
					errs <- err
				}
				if _, err := store.ListServers(ctx); err != nil {
					errs <- err
				}
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent access failed: %v", err)
	}
}

func TestExportSanitizedCopyRemovesSecrets(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "discopanel.db")
	copyFile(t, upstreamFixture, dbPath)
	store := openStore(t, dbPath)
	defer store.Close()
	ctx := context.Background()

	out := filepath.Join(dir, "export.db")
	if err := store.ExportSanitizedCopy(out); err != nil {
		t.Fatal(err)
	}
	if err := store.ExportSanitizedCopy(out); err == nil {
		t.Fatal("export must refuse to overwrite an existing file")
	}

	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"session-token-fixture", "fixturehash", "00112233445566778899aabbccddeeff", "fixture-rcon-password", "$2a$"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("sanitized export still contains %q", secret)
		}
	}

	// Non-secret data is still there, and the live database is untouched
	if !strings.Contains(string(raw), "Project Infinity") {
		t.Error("sanitized export lost non-secret data")
	}
	if _, err := store.GetSession(ctx, "session-token-fixture"); err != nil {
		t.Fatal("live database was modified by the export")
	}
	if v, _ := store.GetSystemSetting(ctx, "jwt_secret"); v == "" {
		t.Fatal("live jwt secret removed by the export")
	}
}
