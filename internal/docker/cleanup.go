package docker

import (
	"context"
	"strings"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"github.com/nickheyer/discopanel/pkg/logger"
)

// OrphanCleanupMode selects how CleanupOrphanedContainers treats containers
// labelled discopanel.managed=true that the database does not reference.
type OrphanCleanupMode string

const (
	// OrphanCleanupSafe removes only stopped containers whose server/module id
	// label is unknown to the database. Everything else is logged and kept.
	OrphanCleanupSafe OrphanCleanupMode = "safe"
	// OrphanCleanupOff never removes anything.
	OrphanCleanupOff OrphanCleanupMode = "off"
)

// KnownOwners describes what the database knows about. All maps must be
// built from successful database reads: callers must NOT run the cleanup when
// listing servers or modules failed, or every container would look orphaned.
type KnownOwners struct {
	ContainerIDs map[string]bool // container IDs referenced by servers/modules
	ServerIDs    map[string]bool // server IDs present in the database
	ModuleIDs    map[string]bool // module IDs present in the database
}

// OrphanDecision is what the cleanup decided for one container.
type OrphanDecision int

const (
	OrphanKeepTracked  OrphanDecision = iota // referenced by the database
	OrphanKeepOwned                          // its server/module still exists; only the container ID is stale
	OrphanKeepRunning                        // unknown owner but running: never removed automatically
	OrphanKeepDisabled                       // cleanup disabled by configuration
	OrphanRemove                             // stopped and owned by nothing in the database
)

// ClassifyOrphan decides what to do with a managed container. It is a pure
// function so the safety rules can be unit tested without Docker.
func ClassifyOrphan(mode OrphanCleanupMode, known KnownOwners, id, state string, labels map[string]string) OrphanDecision {
	if known.ContainerIDs[id] {
		return OrphanKeepTracked
	}
	if sid := labels["discopanel.server.id"]; sid != "" && known.ServerIDs[sid] {
		return OrphanKeepOwned
	}
	if mid := labels["discopanel.module.id"]; mid != "" && known.ModuleIDs[mid] {
		return OrphanKeepOwned
	}
	if mode == OrphanCleanupOff {
		return OrphanKeepDisabled
	}
	switch strings.ToLower(state) {
	case "running", "restarting", "paused":
		return OrphanKeepRunning
	}
	return OrphanRemove
}

// CleanupOrphanedContainers removes managed containers that no longer belong
// to anything in the database, following the safety rules in ClassifyOrphan.
// Containers are never force-removed while running, and containers whose
// server or module still exists are always kept (the panel recreates or
// re-adopts them on the next start).
func (c *Client) CleanupOrphanedContainers(ctx context.Context, mode OrphanCleanupMode, known KnownOwners, log *logger.Logger) error {
	filterArgs := filters.NewArgs()
	filterArgs.Add("label", "discopanel.managed=true")

	containers, err := c.docker.ContainerList(ctx, container.ListOptions{
		All:     true,
		Filters: filterArgs,
	})
	if err != nil {
		return err
	}

	for _, cont := range containers {
		name := shortID(cont.ID)
		if len(cont.Names) > 0 {
			name = strings.TrimPrefix(cont.Names[0], "/")
		}

		switch ClassifyOrphan(mode, known, cont.ID, cont.State, cont.Labels) {
		case OrphanKeepTracked:
			continue
		case OrphanKeepOwned:
			log.Warn("Container %s (%s) belongs to a known server/module but its ID is not the one recorded in the database; keeping it", shortID(cont.ID), name)
		case OrphanKeepRunning:
			log.Warn("Found running managed container %s (%s) that is not tracked in the database; leaving it running. Remove it manually if it is no longer needed", shortID(cont.ID), name)
		case OrphanKeepDisabled:
			log.Info("Found untracked managed container %s (%s); orphan cleanup is disabled, keeping it", shortID(cont.ID), name)
		case OrphanRemove:
			log.Info("Removing stopped orphaned container %s (%s); its data directory is not touched", shortID(cont.ID), name)
			if err := c.docker.ContainerRemove(ctx, cont.ID, container.RemoveOptions{}); err != nil {
				log.Error("Failed to remove orphaned container %s: %v", shortID(cont.ID), err)
			}
		}
	}

	return nil
}
