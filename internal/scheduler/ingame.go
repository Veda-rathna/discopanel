package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	storage "github.com/nickheyer/discopanel/internal/db"
	v1 "github.com/nickheyer/discopanel/pkg/proto/discopanel/v1"
)

// In-game backup command.
//
// Players can start a backup task from inside Minecraft in two ways:
//   - "/backup" on servers that log player commands (Paper, Spigot, Purpur, Folia and other
//     Bukkit-based servers log "<player> issued server command: /backup").
//   - "!backup" typed in chat, which works on every server type including Vanilla, Forge,
//     NeoForge and Fabric, because chat messages are always printed to the console.
//
// The panel watches the server console for these lines; no plugin or mod is needed.

var (
	ansiEscape = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)

	// "[12:00:00 INFO]: Steve issued server command: /backup"
	// The prefix may not contain < or > so player chat can never be mistaken for this line.
	playerCommandLine = regexp.MustCompile(`^[^<>]*\]:\s+(\.?[A-Za-z0-9_]{1,16}) issued server command: /([A-Za-z0-9_-]+)(?:\s.*)?$`)

	// "[12:00:00] [Server thread/INFO]: <Steve> !backup" (optionally "[Not Secure] <Steve> ...")
	playerChatLine = regexp.MustCompile(`^[^<>]*\]:\s+(?:\[Not Secure\]\s+)?<(\.?[A-Za-z0-9_]{1,16})>\s+!([A-Za-z0-9_-]+)\s*$`)

	ingameCommandPattern = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
)

// parseInGameCommand extracts the player and command word from a console line, if it is a
// player running "/word" (on servers that log commands) or typing "!word" in chat.
func parseInGameCommand(line string) (player, command string, ok bool) {
	if !strings.Contains(line, "issued server command: /") && !strings.Contains(line, "> !") {
		return "", "", false
	}
	line = strings.TrimSpace(ansiEscape.ReplaceAllString(line, ""))
	if m := playerCommandLine.FindStringSubmatch(line); m != nil {
		return m[1], strings.ToLower(m[2]), true
	}
	if m := playerChatLine.FindStringSubmatch(line); m != nil {
		return m[1], strings.ToLower(m[2]), true
	}
	return "", "", false
}

// HandleConsoleLine receives live console output from every server container and starts a
// backup when a player asks for one. It returns immediately; any work runs in the background.
func (s *Scheduler) HandleConsoleLine(containerID, line string) {
	player, command, ok := parseInGameCommand(line)
	if !ok {
		return
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.handleInGameCommand(containerID, player, command)
	}()
}

func (s *Scheduler) handleInGameCommand(containerID, player, command string) {
	ctx := context.Background()

	server, err := s.serverByContainer(ctx, containerID)
	if err != nil || server == nil {
		return
	}

	tasks, err := s.store.ListScheduledTasks(ctx, server.ID)
	if err != nil {
		s.log.Error("In-game backup: failed to list tasks for server %s: %v", server.Name, err)
		return
	}

	// Pick the first enabled backup task (by name, for a stable choice) that listens for this command
	var candidates []*storage.ScheduledTask
	configs := map[string]BackupTaskConfig{}
	for _, t := range tasks {
		if t.TaskType != storage.TaskTypeBackup || t.Status != storage.TaskStatusEnabled {
			continue
		}
		cfg, err := parseBackupConfig(t.Config)
		if err != nil || !cfg.InGame.Enabled || cfg.InGame.Command != command {
			continue
		}
		candidates = append(candidates, t)
		configs[t.ID] = cfg
	}
	if len(candidates) == 0 {
		return // Not a command we handle; stay silent so other plugins/mods can use it
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].Name < candidates[j].Name })
	task := candidates[0]
	cfg := configs[task.ID]

	if !s.playerMayBackup(server, cfg.InGame, player) {
		s.log.Info("In-game backup: %s is not allowed to run !%s on server %s", player, command, server.Name)
		s.tellraw(ctx, server, player, "You don't have permission to start a backup.", "red")
		return
	}

	if wait := s.claimInGameCooldown(task.ID, cfg.InGame.CooldownSecs); wait > 0 {
		s.tellraw(ctx, server, player, fmt.Sprintf("A backup was made recently. Try again in %s.", formatWait(wait)), "yellow")
		return
	}

	s.log.Info("In-game backup: %s requested backup task %q on server %s", player, task.Name, server.Name)
	if cfg.Announce {
		s.tellraw(ctx, server, "@a", fmt.Sprintf("%s requested a server backup.", player), "yellow")
	} else {
		s.tellraw(ctx, server, player, "Backup started...", "yellow")
	}

	execution, err := s.executeTask(task, "ingame:"+player, v1.TriggeredEventType_TRIGGERED_EVENT_TYPE_UNSPECIFIED, nil)
	switch {
	case err != nil || execution == nil:
		s.releaseInGameCooldown(task.ID)
		if !cfg.Announce { // announce mode already told everyone it failed
			msg := "Backup failed. Check the panel for details."
			if err != nil && strings.Contains(err.Error(), "already running") {
				msg = "A backup is already running. Please wait for it to finish."
			}
			s.tellraw(ctx, server, player, msg, "red")
		}
	case execution.Status == storage.ExecutionStatusCompleted:
		if !cfg.Announce {
			s.tellraw(ctx, server, player, "Backup complete.", "green")
		}
	default:
		s.releaseInGameCooldown(task.ID)
		if !cfg.Announce {
			s.tellraw(ctx, server, player, fmt.Sprintf("Backup did not finish (%s).", execution.Status), "red")
		}
	}
}

func (s *Scheduler) serverByContainer(ctx context.Context, containerID string) (*storage.Server, error) {
	servers, err := s.store.ListServers(ctx)
	if err != nil {
		return nil, err
	}
	for _, srv := range servers {
		if srv.ContainerID != "" && srv.ContainerID == containerID {
			return srv, nil
		}
	}
	return nil, nil
}

func (s *Scheduler) playerMayBackup(server *storage.Server, cfg InGameBackupConfig, player string) bool {
	switch cfg.Permission {
	case ingamePermEveryone:
		return true
	case ingamePermList:
		for _, p := range cfg.Players {
			if strings.EqualFold(strings.TrimSpace(p), player) {
				return true
			}
		}
		return false
	default:
		return isServerOperator(server.DataPath, player)
	}
}

// isServerOperator reports whether the player is listed in the server's ops.json
func isServerOperator(dataPath, player string) bool {
	if dataPath == "" {
		return false
	}
	data, err := os.ReadFile(filepath.Join(dataPath, "ops.json"))
	if err != nil {
		return false
	}
	var ops []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(data, &ops); err != nil {
		return false
	}
	for _, op := range ops {
		if strings.EqualFold(op.Name, player) {
			return true
		}
	}
	return false
}

// claimInGameCooldown records an in-game run for the task, or returns how long the player must
// still wait. Claiming up front stops two players who type the command together from both
// starting a backup.
func (s *Scheduler) claimInGameCooldown(taskID string, cooldownSecs int) time.Duration {
	s.ingameMu.Lock()
	defer s.ingameMu.Unlock()
	now := time.Now()
	if last, ok := s.ingameLastRun[taskID]; ok && cooldownSecs > 0 {
		if wait := last.Add(time.Duration(cooldownSecs) * time.Second).Sub(now); wait > 0 {
			return wait
		}
	}
	s.ingameLastRun[taskID] = now
	return 0
}

// A failed run should not lock players out for the whole cooldown
func (s *Scheduler) releaseInGameCooldown(taskID string) {
	s.ingameMu.Lock()
	delete(s.ingameLastRun, taskID)
	s.ingameMu.Unlock()
}

// tellraw sends a coloured chat message to a player (or a selector like @a). Failures are only
// logged: a message that can't be delivered must never fail a backup.
func (s *Scheduler) tellraw(ctx context.Context, server *storage.Server, target, message, color string) {
	if server.Status != storage.StatusRunning || server.ContainerID == "" || s.sender == nil {
		return
	}
	payload, err := json.Marshal([]map[string]string{
		{"text": "[Backup] ", "color": "gold"},
		{"text": message, "color": color},
	})
	if err != nil {
		return
	}
	sendCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if _, err := s.sender.SendCommand(sendCtx, server.ID, fmt.Sprintf("tellraw %s %s", target, payload)); err != nil {
		s.log.Debug("Backup: failed to message %s on server %s: %v", target, server.Name, err)
	}
}

func formatWait(d time.Duration) string {
	d = d.Round(time.Second)
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	m := int(d.Minutes())
	sec := int(d.Seconds()) % 60
	if sec == 0 {
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%dm %ds", m, sec)
}
