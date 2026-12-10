package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	storage "github.com/nickheyer/discopanel/internal/db"
	"github.com/nickheyer/discopanel/pkg/files"
)

// BackupTaskConfig represents configuration for backup tasks
type BackupTaskConfig struct {
	BackupName    string   `json:"backup_name"`
	Paths         []string `json:"paths"`
	Compress      bool     `json:"compress"`
	RetentionDays int      `json:"retention_days"`
	MaxBackups    int      `json:"max_backups"`
	MinBackups    int      `json:"min_backups"`

	// Scope: "world" (default; the world folder and its dimension folders), "full" (the
	// entire server folder) or "custom" (only Paths). Older configs without a scope use
	// "custom" when Paths is set and "world" otherwise.
	Scope string `json:"scope,omitempty"`
	// Glob patterns for files/folders to leave out, e.g. "*.log", "logs/", "world/DIM-1".
	// A trailing slash matches folders only. Patterns without a slash match a name at any depth.
	Exclude []string `json:"exclude,omitempty"`
	// Announce backup start/finish to everyone on the server
	Announce bool `json:"announce,omitempty"`

	// In-game command
	InGame InGameBackupConfig `json:"ingame"`
}

// InGameBackupConfig controls whether players can start this backup from inside the game
type InGameBackupConfig struct {
	Enabled bool `json:"enabled"`
	// Command word players type, without the slash/bang. Defaults to "backup".
	Command string `json:"command,omitempty"`
	// Who may run it: "ops" (default; server operators from ops.json), "everyone" or "list"
	Permission string `json:"permission,omitempty"`
	// Player names allowed when Permission is "list"
	Players []string `json:"players,omitempty"`
	// Minimum seconds between in-game backups (0 = no cooldown)
	CooldownSecs int `json:"cooldown_secs"`
}

const (
	backupScopeWorld  = "world"
	backupScopeFull   = "full"
	backupScopeCustom = "custom"

	ingamePermOps      = "ops"
	ingamePermEveryone = "everyone"
	ingamePermList     = "list"
)

func parseBackupConfig(raw string) (BackupTaskConfig, error) {
	var config BackupTaskConfig
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &config); err != nil {
			return config, fmt.Errorf("invalid backup config: %w", err)
		}
	}
	config.Scope = strings.ToLower(strings.TrimSpace(config.Scope))
	if config.Scope == "" {
		if len(config.Paths) > 0 {
			config.Scope = backupScopeCustom
		} else {
			config.Scope = backupScopeWorld
		}
	}
	config.InGame.Command = strings.ToLower(strings.TrimLeft(strings.TrimSpace(config.InGame.Command), "/!"))
	if config.InGame.Command == "" {
		config.InGame.Command = "backup"
	}
	if config.InGame.Permission == "" {
		config.InGame.Permission = ingamePermOps
	}
	return config, nil
}

// Validates a backup task config before it is saved, so mistakes surface in the UI
// instead of at 3am when the schedule fires.
func ValidateBackupConfig(raw string) error {
	config, err := parseBackupConfig(raw)
	if err != nil {
		return err
	}
	switch config.Scope {
	case backupScopeWorld, backupScopeFull:
	case backupScopeCustom:
		if len(cleanPathList(config.Paths)) == 0 {
			return fmt.Errorf("custom backup scope needs at least one path")
		}
	default:
		return fmt.Errorf("unknown backup scope %q (use world, full or custom)", config.Scope)
	}
	for _, p := range config.Paths {
		if err := validateRelPath(p); err != nil {
			return err
		}
	}
	for _, pattern := range config.Exclude {
		if _, err := path.Match(strings.TrimSuffix(strings.TrimSpace(pattern), "/"), ""); err != nil {
			return fmt.Errorf("invalid exclude pattern %q: %w", pattern, err)
		}
	}
	if config.RetentionDays < 0 || config.MinBackups < 0 || config.MaxBackups < 0 {
		return fmt.Errorf("retention, min and max backups cannot be negative")
	}
	if config.InGame.Enabled {
		if !ingameCommandPattern.MatchString(config.InGame.Command) {
			return fmt.Errorf("in-game command %q may only contain letters, numbers, - and _", config.InGame.Command)
		}
		switch config.InGame.Permission {
		case ingamePermOps, ingamePermEveryone:
		case ingamePermList:
			if len(config.InGame.Players) == 0 {
				return fmt.Errorf("add at least one player who may run the in-game backup command")
			}
		default:
			return fmt.Errorf("unknown in-game permission %q (use ops, everyone or list)", config.InGame.Permission)
		}
		if config.InGame.CooldownSecs < 0 {
			return fmt.Errorf("in-game cooldown cannot be negative")
		}
	}
	return nil
}

// Archives server data into the configured backup directory.
// When the server is running, world saves are paused and flushed over RCON
// first so the files on disk are consistent, then re-enabled afterwards.
func (s *Scheduler) executeBackupTask(ctx context.Context, server *storage.Server, task *storage.ScheduledTask) (string, error) {
	config, err := parseBackupConfig(task.Config)
	if err != nil {
		return "", err
	}

	if s.appConfig == nil || s.appConfig.Storage.BackupDir == "" {
		return "", fmt.Errorf("backup directory is not configured")
	}
	if server.DataPath == "" {
		return "", fmt.Errorf("server has no data directory")
	}

	// Only one backup per server at a time: overlapping runs would fight over save-off/save-on
	// and double the disk load. A scheduled run and an in-game request can easily collide.
	lock := s.serverBackupLock(server.ID)
	if !lock.TryLock() {
		return "", fmt.Errorf("another backup is already running for this server")
	}
	defer lock.Unlock()

	paths, missing, err := resolveBackupPaths(server.DataPath, config.Scope, config.Paths)
	if err != nil {
		return "", err
	}

	// Backups are grouped per server using the unique server data directory name
	destDir := filepath.Join(s.appConfig.Storage.BackupDir, filepath.Base(server.DataPath))
	if err := os.MkdirAll(destDir, 0755); err != nil {
		return "", fmt.Errorf("failed to create backup directory: %w", err)
	}

	backupName := config.BackupName
	if backupName == "" {
		backupName = task.Name
	}
	prefix := files.SanitizePathName(backupName)
	stamp := time.Now().UTC().Format("20060102-150405")
	destPath := filepath.Join(destDir, fmt.Sprintf("%s_%s.zip", prefix, stamp))
	// Never replace an existing backup (two tasks with the same name can
	// finish within the same second)
	for i := 1; fileExists(destPath) || fileExists(destPath+".partial"); i++ {
		destPath = filepath.Join(destDir, fmt.Sprintf("%s_%s-%d.zip", prefix, stamp, i))
	}

	// Refuse to start when the backup disk is nearly full: running out of
	// space mid-backup can also break the Minecraft server itself if the
	// backups share its disk.
	if err := checkBackupSpace(destDir, server.DataPath, paths); err != nil {
		return "", err
	}

	exclude := buildExcludeFunc(config.Exclude)
	// Never archive the backup folder into itself if it lives inside the server directory
	if rel, err := filepath.Rel(server.DataPath, destDir); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		backupRel := filepath.ToSlash(rel)
		userExclude := exclude
		exclude = func(p string, isDir bool) bool {
			if p == backupRel || strings.HasPrefix(p, backupRel+"/") {
				return true
			}
			return userExclude != nil && userExclude(p, isDir)
		}
	}

	if config.Announce {
		s.tellraw(ctx, server, "@a", "Server backup starting...", "yellow")
	}

	// Saves are re-enabled as soon as archiving ends (not after pruning), and on any panic
	var resumeOnce sync.Once
	resume := s.pauseWorldSaves(ctx, server)
	resumeSaves := func() { resumeOnce.Do(resume) }
	defer resumeSaves()

	start := time.Now()
	count, err := files.CreateZipArchiveFiltered(paths, server.DataPath, destPath, config.Compress, exclude)
	resumeSaves()
	if err != nil {
		if config.Announce {
			s.tellraw(ctx, server, "@a", "Server backup failed. Check the panel for details.", "red")
		}
		return "", fmt.Errorf("failed to create backup archive: %w", err)
	}

	var size int64
	if info, err := os.Stat(destPath); err == nil {
		size = info.Size()
	}

	pruned, pruneErr := pruneBackups(destDir, prefix+"_", config.RetentionDays, config.MinBackups, config.MaxBackups)

	if config.Announce {
		s.tellraw(ctx, server, "@a", fmt.Sprintf("Server backup complete (%s).", formatBytes(size)), "green")
	}

	output := fmt.Sprintf("backup created: %s (%d files, %s, took %s)",
		filepath.Base(destPath), count, formatBytes(size), time.Since(start).Round(time.Millisecond))
	if len(missing) > 0 {
		output += fmt.Sprintf("; skipped missing paths: %s", strings.Join(missing, ", "))
	}
	if pruned > 0 {
		output += fmt.Sprintf("; pruned %d old backup(s)", pruned)
	}
	if pruneErr != nil {
		output += fmt.Sprintf("; prune warning: %v", pruneErr)
	}
	return output, nil
}

func fileExists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// minBackupFreeSpace is the free space always left on the backup filesystem.
const minBackupFreeSpace = 1 << 30 // 1 GiB

// checkBackupSpace fails when the free space at destDir is below 1 GiB, or
// below half the uncompressed size of what will be archived (a conservative
// estimate for compressed Minecraft worlds) plus that 1 GiB margin. When free
// space can't be determined the check is skipped.
func checkBackupSpace(destDir, dataPath string, paths []string) error {
	free, err := files.FreeSpace(destDir)
	if err != nil {
		return nil
	}
	var total int64
	for _, p := range paths {
		if size, err := files.CalculateDirSize(filepath.Join(dataPath, p)); err == nil {
			total += size
		}
	}
	need := uint64(minBackupFreeSpace)
	if total > 0 {
		need += uint64(total) / 2
	}
	if free < need {
		return fmt.Errorf("not enough free space for a backup in %s: %s free, about %s needed (data to archive: %s)",
			destDir, formatBytes(int64(free)), formatBytes(int64(need)), formatBytes(total))
	}
	return nil
}

func (s *Scheduler) serverBackupLock(serverID string) *sync.Mutex {
	v, _ := s.backupLocks.LoadOrStore(serverID, &sync.Mutex{})
	return v.(*sync.Mutex)
}

// Builds a matcher for exclude patterns. Returns nil when there is nothing to exclude.
func buildExcludeFunc(patterns []string) files.ZipExcludeFunc {
	type rule struct {
		pattern string
		dirOnly bool
		anchor  bool // pattern contains a slash, so it matches the full relative path
	}
	var rules []rule
	for _, p := range patterns {
		p = strings.TrimSpace(filepath.ToSlash(p))
		p = strings.TrimPrefix(p, "./")
		if p == "" {
			continue
		}
		r := rule{}
		if strings.HasSuffix(p, "/") {
			r.dirOnly = true
			p = strings.TrimRight(p, "/")
		}
		p = strings.TrimPrefix(p, "/")
		if p == "" {
			continue
		}
		r.anchor = strings.Contains(p, "/")
		r.pattern = p
		rules = append(rules, r)
	}
	if len(rules) == 0 {
		return nil
	}
	return func(rel string, isDir bool) bool {
		base := path.Base(rel)
		for _, r := range rules {
			if r.dirOnly && !isDir {
				continue
			}
			target := base
			if r.anchor {
				target = rel
			}
			if ok, _ := path.Match(r.pattern, target); ok {
				return true
			}
		}
		return false
	}
}

func validateRelPath(p string) error {
	rel := filepath.Clean(strings.TrimSpace(p))
	if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("invalid backup path %q: must be relative to the server directory", p)
	}
	return nil
}

func cleanPathList(requested []string) []string {
	cleaned := make([]string, 0, len(requested))
	for _, p := range requested {
		if strings.TrimSpace(p) == "" {
			continue
		}
		rel := filepath.Clean(strings.TrimSpace(p))
		if rel == "." {
			continue
		}
		cleaned = append(cleaned, rel)
	}
	return cleaned
}

// Works out which paths (relative to the server data directory) to archive for the given
// scope, plus any custom paths that were configured but do not exist.
func resolveBackupPaths(dataPath, scope string, requested []string) (paths []string, missing []string, err error) {
	for _, p := range requested {
		if err := validateRelPath(p); err != nil {
			return nil, nil, err
		}
	}
	cleaned := cleanPathList(requested)

	switch {
	case scope == backupScopeFull:
		entries, err := os.ReadDir(dataPath)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to read server directory: %w", err)
		}
		for _, e := range entries {
			paths = append(paths, e.Name())
		}
		if len(paths) == 0 {
			return nil, nil, fmt.Errorf("server directory is empty, nothing to back up")
		}
		return paths, nil, nil

	case scope == backupScopeWorld || len(cleaned) == 0:
		// Default backup: archive the server's world directory and any dimension siblings
		worldDirs, err := files.FindWorldDirs(dataPath)
		if err != nil {
			return nil, nil, fmt.Errorf("no world directory found to back up (configure explicit paths for a custom layout): %w", err)
		}
		for _, dir := range worldDirs {
			rel, err := filepath.Rel(dataPath, dir)
			if err != nil {
				return nil, nil, fmt.Errorf("failed to resolve world directory: %w", err)
			}
			paths = append(paths, rel)
		}
		return paths, nil, nil
	}

	for _, rel := range cleaned {
		if _, err := os.Stat(filepath.Join(dataPath, rel)); err != nil {
			missing = append(missing, rel)
			continue
		}
		paths = append(paths, rel)
	}
	if len(paths) == 0 {
		return nil, nil, fmt.Errorf("none of the configured backup paths exist in the server directory")
	}
	return paths, missing, nil
}

// Disables auto-saving and flushes pending world writes so the files on disk are consistent while they are archived.
// The returned function re-enables saving and is safe to call even when the server was offline or the save commands failed.
func (s *Scheduler) pauseWorldSaves(ctx context.Context, server *storage.Server) func() {
	if server.Status != storage.StatusRunning || server.ContainerID == "" {
		return func() {}
	}

	if _, err := s.sender.SendCommand(ctx, server.ID, "save-off"); err != nil {
		s.log.Warn("Backup: failed to disable world saves on server %s (continuing anyway): %v", server.Name, err)
		return func() {}
	}

	if _, err := s.sender.SendCommand(ctx, server.ID, "save-all flush"); err != nil {
		s.log.Warn("Backup: failed to flush world saves on server %s: %v", server.Name, err)
	} else {
		// Give the server a moment to finish writing chunks to disk
		select {
		case <-ctx.Done():
		case <-time.After(3 * time.Second):
		}
	}

	return func() {
		// Use a fresh context so saves are re-enabled even if the task was cancelled or timed out
		resumeCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := s.sender.SendCommand(resumeCtx, server.ID, "save-on"); err != nil {
			s.log.Error("Backup: failed to re-enable world saves on server %s: %v", server.Name, err)
		}
	}
}

// Removes old backups matching prefix in dir, keeping at most maxBackups (0 = unlimited) and dropping any older than retentionDays.
// Age-based expiry never reduces the backup count below minBackups (at minimum the most recent backup is always kept),
// while maxBackups is a hard cap that takes precedence over minBackups.
// Returns the number of backups removed.
func pruneBackups(dir, prefix string, retentionDays, minBackups, maxBackups int) (int, error) {
	if retentionDays <= 0 && maxBackups <= 0 {
		return 0, nil
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, fmt.Errorf("failed to read backup directory: %w", err)
	}

	type backupFile struct {
		name    string
		modTime time.Time
	}
	var backups []backupFile
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), prefix) || !strings.HasSuffix(entry.Name(), ".zip") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		backups = append(backups, backupFile{name: entry.Name(), modTime: info.ModTime()})
	}

	// Newest first
	sort.Slice(backups, func(i, j int) bool {
		return backups[i].modTime.After(backups[j].modTime)
	})

	toDelete := make(map[string]bool)
	if maxBackups > 0 {
		for _, b := range backups[min(maxBackups, len(backups)):] {
			toDelete[b.name] = true
		}
	}
	if retentionDays > 0 {
		cutoff := time.Now().AddDate(0, 0, -retentionDays)
		// Keep the newest minBackups regardless of age (always at least the most recent backup)
		protected := max(minBackups, 1)
		for _, b := range backups[min(protected, len(backups)):] {
			if b.modTime.Before(cutoff) {
				toDelete[b.name] = true
			}
		}
	}

	pruned := 0
	var firstErr error
	for name := range toDelete {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		pruned++
	}
	return pruned, firstErr
}

func formatBytes(size int64) string {
	const unit = 1024
	if size < unit {
		return fmt.Sprintf("%d B", size)
	}
	div, exp := int64(unit), 0
	for n := size / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(size)/float64(div), "KMGTPE"[exp])
}
