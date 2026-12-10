package db

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/nickheyer/discopanel/internal/config"
	"github.com/nickheyer/discopanel/internal/rbac"
)

// Regression test: the casbin gorm adapter begins a transaction and then
// writes through another pooled connection. With _txlock=immediate this
// deadlocked until busy_timeout and startup failed with "database is
// locked". Uses the production connection pool size.
func TestRBACSeedOnStoreDoesNotDeadlock(t *testing.T) {
	for _, name := range []string{"fresh", "upgrade"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "discopanel.db")
			if name == "upgrade" {
				copyFile(t, upstreamFixture, path)
			}
			cfg := &config.Config{}
			cfg.Database.Path = path
			cfg.Database.AutoMigrate = true
			cfg.Database.MaxConnections = 25
			store, err := NewSQLiteStore(cfg)
			if err != nil {
				t.Fatalf("open store: %v", err)
			}
			defer store.Close()

			done := make(chan error, 1)
			go func() {
				enf, err := rbac.NewEnforcer(store.DB())
				if err == nil {
					err = enf.SeedDefaultPolicies(false)
				}
				done <- err
			}()
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("seed RBAC policies: %v", err)
				}
			case <-time.After(8 * time.Second):
				t.Fatal("RBAC seeding blocked (database lock deadlock)")
			}
		})
	}
}
