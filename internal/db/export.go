package db

import (
	"fmt"
	"os"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// ExportSanitizedCopy writes a consistent copy of the database to dest with
// every credential removed, for inclusion in support/diagnostic bundles.
//
// Removed: sessions, API tokens, module token plaintext, password hashes,
// invite codes/PINs, secret-looking system settings (including the JWT signing
// secret, which would otherwise let anyone holding the bundle forge admin
// sessions), and secret server settings (RCON password, CurseForge API key,
// management server secrets). The copy is VACUUMed afterwards so deleted
// values don't survive in free pages. The live database is never modified.
func (s *Store) ExportSanitizedCopy(dest string) error {
	if _, err := os.Stat(dest); err == nil {
		return fmt.Errorf("refusing to overwrite existing file %s", dest)
	}
	if err := s.db.Exec("VACUUM INTO ?", dest).Error; err != nil {
		return fmt.Errorf("snapshot database: %w", err)
	}

	cp, err := gorm.Open(sqlite.Open(dest), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		os.Remove(dest)
		return fmt.Errorf("open snapshot: %w", err)
	}
	sqlDB, err := cp.DB()
	if err != nil {
		os.Remove(dest)
		return err
	}
	defer sqlDB.Close()

	if err := sanitize(cp); err != nil {
		sqlDB.Close()
		os.Remove(dest)
		return fmt.Errorf("sanitize snapshot: %w", err)
	}
	if err := cp.Exec("VACUUM").Error; err != nil {
		sqlDB.Close()
		os.Remove(dest)
		return fmt.Errorf("compact snapshot: %w", err)
	}
	return nil
}

func sanitize(tx *gorm.DB) error {
	all := tx.Session(&gorm.Session{AllowGlobalUpdate: true})
	steps := []func() error{
		func() error { return all.Delete(&Session{}).Error },
		func() error { return all.Delete(&APIToken{}).Error },
		func() error {
			return all.Model(&User{}).Select("PasswordHash").Updates(&User{PasswordHash: ""}).Error
		},
		func() error {
			return all.Model(&RegistrationInvite{}).
				Updates(map[string]any{"code": gorm.Expr("'redacted-' || id"), "pin_hash": ""}).Error
		},
		func() error {
			return all.Model(&Module{}).Select("TokenPlaintext").Updates(&Module{TokenPlaintext: ""}).Error
		},
		func() error {
			return all.Where("lower(key) LIKE ? OR lower(key) LIKE ? OR lower(key) LIKE ? OR lower(key) LIKE ?",
				"%secret%", "%token%", "%password%", "%key%").Delete(&SystemSetting{}).Error
		},
		func() error {
			return all.Model(&ServerConfig{}).
				Select("RCONPassword", "CFAPIKey", "ManagementServerSecret", "ManagementServerTLSKeystorePassword").
				Updates(&ServerConfig{}).Error
		},
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

// RedactServerConfig returns a copy of cfg with secret values replaced, for
// diagnostics output.
func RedactServerConfig(cfg *ServerConfig) *ServerConfig {
	if cfg == nil {
		return nil
	}
	c := *cfg
	redacted := "[redacted]"
	for _, p := range []**string{&c.RCONPassword, &c.CFAPIKey, &c.ManagementServerSecret, &c.ManagementServerTLSKeystorePassword} {
		if *p != nil && **p != "" {
			*p = &redacted
		}
	}
	return &c
}
