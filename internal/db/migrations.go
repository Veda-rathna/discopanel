package db

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func allModels() []any {
	return []any{
		&Server{},
		&ServerConfig{},
		&Mod{},
		&IndexedModpack{},
		&IndexedModpackFile{},
		&ModpackFavorite{},
		&ProxyConfig{},
		&ProxyListener{},
		&User{},
		&Role{},
		&UserRole{},
		&Session{},
		&APIToken{},
		&RegistrationInvite{},
		&ScheduledTask{},
		&TaskExecution{},
		&ModuleTemplate{},
		&Module{},
		&SystemSetting{},
	}
}

// schemaFingerprintKey is the system_settings key holding the fingerprint of
// the schema the database was last migrated to.
const schemaFingerprintKey = "schema_fingerprint"

// Migrate brings the database schema up to date.
//
// Safety properties:
//   - The database is integrity-checked before anything is changed.
//   - Before the schema is changed, a consistent copy is written with VACUUM
//     INTO to a NEW timestamped file next to the database. Existing backups are
//     never overwritten or deleted (VACUUM INTO refuses to overwrite files).
//   - The backup is only taken when the schema actually needs to change (the
//     binary's schema fingerprint differs from the one recorded after the last
//     successful migration), so restarts don't pile up identical copies.
//   - Migration IDs are append-only; never rename or remove an entry in
//     migrations() once it has shipped.
func (s *Store) Migrate() error {
	fingerprint, err := schemaFingerprint(s.db)
	if err != nil {
		return fmt.Errorf("failed to compute schema fingerprint: %w", err)
	}

	hasTables, err := s.hasUserTables()
	if err != nil {
		return fmt.Errorf("failed to inspect database: %w", err)
	}

	backupPath := ""
	if hasTables {
		if err := s.quickCheck(); err != nil {
			return fmt.Errorf("database integrity check failed, refusing to migrate (restore from a backup): %w", err)
		}
		if s.storedFingerprint() != fingerprint {
			backupPath, err = s.backupDB()
			if err != nil {
				return fmt.Errorf("pre-migration backup failed, refusing to migrate: %w", err)
			}
		}
	}

	failed := func(stage string, err error) error {
		if backupPath != "" {
			return fmt.Errorf("%s failed: %w (the pre-migration backup is at %s)", stage, err, backupPath)
		}
		return fmt.Errorf("%s failed: %w", stage, err)
	}

	// Create all tables/columns (additive; gorm never drops columns here)
	if err := s.db.AutoMigrate(allModels()...); err != nil {
		return failed("schema migration", err)
	}

	m := gormigrate.New(s.db, &gormigrate.Options{
		TableName:                 "migrations",
		IDColumnName:              "id",
		IDColumnSize:              200,
		UseTransaction:            true,
		ValidateUnknownMigrations: false,
	}, migrations())

	if err := m.Migrate(); err != nil {
		return failed("data migration", err)
	}

	if err := seeds(s); err != nil {
		return failed("seed", err)
	}

	if err := s.db.Save(&SystemSetting{Key: schemaFingerprintKey, Value: fingerprint}).Error; err != nil {
		// Not fatal: the next start just takes one more backup.
		log.Printf("[migrate] Warning: could not record schema fingerprint: %v", err)
	}

	log.Println("[migrate] Migration complete")
	return nil
}

// hasUserTables reports whether the database already contains tables.
func (s *Store) hasUserTables() (bool, error) {
	var count int
	row := s.db.Raw("SELECT count(*) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'").Row()
	if err := row.Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

// quickCheck runs SQLite's fast structural integrity check.
func (s *Store) quickCheck() error {
	var result string
	if err := s.db.Raw("PRAGMA quick_check").Row().Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("PRAGMA quick_check: %s", result)
	}
	return nil
}

// storedFingerprint returns the fingerprint recorded by the last successful
// migration, or "" if none (older databases, or no system_settings table yet).
func (s *Store) storedFingerprint() string {
	var value string
	row := s.db.Raw("SELECT value FROM system_settings WHERE key = ?", schemaFingerprintKey).Row()
	if err := row.Scan(&value); err != nil {
		return ""
	}
	return value
}

// schemaFingerprint hashes everything that determines what Migrate will do:
// every model's table, columns, column types and indexes, plus the list of
// data migration IDs.
func schemaFingerprint(db *gorm.DB) (string, error) {
	h := sha256.New()
	cache := &sync.Map{}
	for _, model := range allModels() {
		sch, err := schema.Parse(model, cache, db.NamingStrategy)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "table:%s\n", sch.Table)
		cols := make([]string, 0, len(sch.Fields))
		for _, f := range sch.Fields {
			if f.DBName == "" {
				continue
			}
			cols = append(cols, fmt.Sprintf("%s|%s|%d|%v|%v|%v", f.DBName, f.DataType, f.Size, f.PrimaryKey, f.NotNull, f.Unique))
		}
		sort.Strings(cols)
		for _, c := range cols {
			fmt.Fprintf(h, "col:%s\n", c)
		}
		idx := make([]string, 0)
		for _, i := range sch.ParseIndexes() {
			fields := make([]string, 0, len(i.Fields))
			for _, f := range i.Fields {
				fields = append(fields, f.DBName)
			}
			idx = append(idx, fmt.Sprintf("%s|%s|%s|%s", i.Name, i.Class, i.Where, strings.Join(fields, ",")))
		}
		sort.Strings(idx)
		for _, i := range idx {
			fmt.Fprintf(h, "idx:%s\n", i)
		}
	}
	for _, m := range migrations() {
		fmt.Fprintf(h, "migration:%s\n", m.ID)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func seeds(s *Store) error {
	for _, seed := range []func() error{
		s.SeedSystemRoles,
		s.SeedGlobalSettings,
	} {
		if err := seed(); err != nil {
			return err
		}
	}
	return nil
}

func migrations() []*gormigrate.Migration {
	return []*gormigrate.Migration{
		{
			ID: "20260306_001_retry_backfill_user_roles",
			Migrate: func(tx *gorm.DB) error {
				// Find users that have no entry in user_roles
				var usersWithoutRoles []User
				if err := tx.Where("id NOT IN (SELECT DISTINCT user_id FROM user_roles)").
					Order("created_at ASC").
					Find(&usersWithoutRoles).Error; err != nil {
					return err
				}

				if len(usersWithoutRoles) == 0 {
					return nil
				}

				var adminCount int64
				tx.Model(&UserRole{}).Where("role_name = ?", "admin").Count(&adminCount)

				for i, user := range usersWithoutRoles {
					roleName := "user"
					if i == 0 && adminCount == 0 {
						roleName = "admin"
					}
					ur := UserRole{
						ID:       user.ID + "-" + roleName,
						UserID:   user.ID,
						RoleName: roleName,
						Source:   "migration",
					}
					if err := tx.Create(&ur).Error; err != nil {
						return fmt.Errorf("failed to assign role %s to user %s: %w", roleName, user.Username, err)
					}
					log.Printf("[migrate] Assigned role '%s' to user '%s'", roleName, user.Username)
				}

				return nil
			},
			Rollback: func(tx *gorm.DB) error {
				return tx.Where("source = ?", "migration").Delete(&UserRole{}).Error
			},
		},
	}
}

// backupDB writes a consistent copy of the database to a new timestamped file
// next to it and returns its path. It never overwrites or removes anything.
func (s *Store) backupDB() (string, error) {
	if s.cfg.Database.Path == "" || s.cfg.Database.Path == ":memory:" {
		return "", nil
	}

	stamp := time.Now().UTC().Format("20060102-150405")
	backupPath := fmt.Sprintf("%s.pre-migrate-%s.bak", s.cfg.Database.Path, stamp)
	for i := 1; ; i++ {
		if _, err := os.Stat(backupPath); os.IsNotExist(err) {
			break
		}
		backupPath = fmt.Sprintf("%s.pre-migrate-%s-%d.bak", s.cfg.Database.Path, stamp, i)
	}

	// VACUUM INTO produces a transactionally consistent snapshot (including
	// any content still in the WAL file) and fails rather than overwrite.
	if err := s.db.Exec("VACUUM INTO ?", backupPath).Error; err != nil {
		return "", fmt.Errorf("VACUUM INTO %s: %w", backupPath, err)
	}
	if info, err := os.Stat(backupPath); err != nil || info.Size() == 0 {
		return "", fmt.Errorf("backup %s was not written correctly", backupPath)
	}

	log.Printf("[migrate] Schema change detected; database backed up to %s", backupPath)
	return backupPath, nil
}
