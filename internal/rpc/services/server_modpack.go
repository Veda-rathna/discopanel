package services

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"connectrpc.com/connect"
	"github.com/nickheyer/discopanel/internal/config"
	storage "github.com/nickheyer/discopanel/internal/db"
	"github.com/nickheyer/discopanel/internal/indexers"
)

// Modpack version handling for servers.
//
// The itzg/minecraft-server image resolves "latest" modpack versions on every
// container start, which means a modpack silently upgrades whenever a newer
// version is published. To let users stop that, a server can be pinned to a
// specific modpack version (CF_PAGE_URL .../files/<id> for CurseForge,
// MODRINTH_VERSION for Modrinth). When auto-update is turned off and no version
// is chosen, we pin to the version already installed on disk, or to the newest
// version available right now.

const latestModpackVersion = "latest"

// Manifest files written by itzg/mc-image-helper into the server data directory.
const (
	curseForgeManifestFile = ".curseforge-manifest.json"
	modrinthManifestFile   = ".modrinth-modpack-manifest.json"
)

// newModpackIndexer creates an indexer client, loading the CurseForge API key
// from global settings when needed.
func newModpackIndexer(ctx context.Context, store *storage.Store, cfg *config.Config, name string) (indexers.ModpackIndexer, error) {
	apiKey := ""
	if name == "fuego" {
		globalSettings, _, err := store.GetGlobalSettings(ctx)
		if err != nil || globalSettings == nil {
			return nil, connect.NewError(connect.CodeInternal, fmt.Errorf("failed to get global settings"))
		}
		if globalSettings.CFAPIKey != nil {
			apiKey = *globalSettings.CFAPIKey
		}
		if apiKey == "" {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("CurseForge API key not configured"))
		}
	}
	idx, err := indexers.NewIndexer(name, apiKey, cfg)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err)
	}
	return idx, nil
}

// normalizeModpackVersion turns "" and "latest" into "".
func normalizeModpackVersion(v string) string {
	v = strings.TrimSpace(v)
	if strings.EqualFold(v, latestModpackVersion) {
		return ""
	}
	return v
}

// installedModpackVersion reads the version that itzg installed into the
// server's data directory. Returns "" when nothing is installed yet.
func installedModpackVersion(dataPath, indexer string) string {
	switch indexer {
	case "fuego":
		data, err := os.ReadFile(filepath.Join(dataPath, curseForgeManifestFile))
		if err != nil {
			return ""
		}
		var m struct {
			FileID int `json:"fileId"`
		}
		if json.Unmarshal(data, &m) != nil || m.FileID == 0 {
			return ""
		}
		return strconv.Itoa(m.FileID)
	case "modrinth":
		data, err := os.ReadFile(filepath.Join(dataPath, modrinthManifestFile))
		if err != nil {
			return ""
		}
		var m struct {
			VersionID string `json:"versionId"`
		}
		if json.Unmarshal(data, &m) != nil {
			return ""
		}
		return m.VersionID
	}
	return ""
}

// newestModpackVersion asks the indexer for the newest release of a modpack
// (falling back to the newest file of any type).
func (s *ServerService) newestModpackVersion(ctx context.Context, modpack *storage.IndexedModpack) (string, error) {
	idx, err := newModpackIndexer(ctx, s.store, s.config, modpack.Indexer)
	if err != nil {
		return "", err
	}
	files, err := idx.GetModpackFiles(ctx, modpack.IndexerID)
	if err != nil {
		return "", err
	}
	var newest, newestRelease *indexers.ModpackFile
	for i := range files {
		f := &files[i]
		if newest == nil || f.FileDate.After(newest.FileDate) {
			newest = f
		}
		if f.ReleaseType == "release" && (newestRelease == nil || f.FileDate.After(newestRelease.FileDate)) {
			newestRelease = f
		}
	}
	if newestRelease != nil {
		return newestRelease.ID, nil
	}
	if newest != nil {
		return newest.ID, nil
	}
	return "", fmt.Errorf("no versions found for modpack %s", modpack.ID)
}

// applyModpackConfig writes the container settings for a modpack at the given
// version ("" = always latest). It also switches the server's mod loader to
// the matching modpack platform.
func applyModpackConfig(server *storage.Server, cfg *storage.ServerConfig, modpack *storage.IndexedModpack, version string) {
	switch modpack.Indexer {
	case "fuego":
		server.ModLoader = storage.ModLoaderAutoCurseForge
		pageURL := strings.TrimRight(modpack.WebsiteURL, "/")
		if version != "" {
			pageURL = fmt.Sprintf("%s/files/%s", pageURL, version)
		}
		cfg.CFPageURL = &pageURL
		// A leftover file ID would override the version chosen here
		empty := ""
		cfg.CFFileID = &empty
	case "modrinth":
		server.ModLoader = storage.ModLoaderModrinth
		project := modpack.IndexerID
		cfg.ModrinthModpack = &project
		// itzg expects the version in MODRINTH_VERSION, not as "project:version"
		v := version
		cfg.ModrinthVersion = &v
		downloadDeps := "required"
		cfg.ModrinthDownloadDependencies = &downloadDeps
		if version == "" {
			versionType := "release"
			cfg.ModrinthModpackVersionType = &versionType
		} else {
			cfg.ModrinthModpackVersionType = nil
		}
	}
}

// supportsModpackVersions reports whether the modpack can be pinned/changed.
// Manually uploaded modpacks are a fixed zip file and never update.
func supportsModpackVersions(modpack *storage.IndexedModpack) bool {
	return modpack != nil && (modpack.Indexer == "fuego" || modpack.Indexer == "modrinth")
}

// chooseModpackVersion decides which version to pin. requested is the version
// the user picked ("" = latest). When auto-update is off and no version was
// picked, it pins to the installed version (if preferInstalled) or the newest
// version available now.
func (s *ServerService) chooseModpackVersion(ctx context.Context, server *storage.Server, modpack *storage.IndexedModpack, requested string, autoUpdate, preferInstalled bool) string {
	version := normalizeModpackVersion(requested)
	if version != "" || autoUpdate {
		return version
	}
	if preferInstalled {
		if installed := installedModpackVersion(server.DataPath, modpack.Indexer); installed != "" {
			return installed
		}
	}
	newest, err := s.newestModpackVersion(ctx, modpack)
	if err != nil {
		s.log.Warn("Could not resolve newest version of modpack %s, it will be pinned after first install: %v", modpack.ID, err)
		return ""
	}
	return newest
}

// findServerModpack returns the indexed modpack a server uses. Servers created
// before modpack tracking was added are matched from their container config.
func (s *ServerService) findServerModpack(ctx context.Context, server *storage.Server, cfg *storage.ServerConfig) *storage.IndexedModpack {
	if server.ModpackID != "" {
		if mp, err := s.store.GetIndexedModpack(ctx, server.ModpackID); err == nil && mp != nil {
			return mp
		}
	}
	if cfg == nil {
		return nil
	}
	switch server.ModLoader {
	case storage.ModLoaderAutoCurseForge:
		if cfg.CFPageURL != nil && *cfg.CFPageURL != "" {
			base, _ := splitCurseForgePageURL(*cfg.CFPageURL)
			if mp, err := s.store.GetModpackByWebsiteURL(ctx, base); err == nil && mp != nil {
				return mp
			}
		}
	case storage.ModLoaderModrinth:
		if cfg.ModrinthModpack != nil && *cfg.ModrinthModpack != "" {
			project, _ := splitModrinthProjectSpec(*cfg.ModrinthModpack)
			if mp, err := s.store.GetIndexedModpack(ctx, "modrinth-"+project); err == nil && mp != nil {
				return mp
			}
			if mp, err := s.store.GetModpackBySlug(ctx, project); err == nil && mp != nil && mp.Indexer == "modrinth" {
				return mp
			}
		}
	}
	return nil
}

// currentModpackVersion returns the version the server's config is pinned to ("" = latest).
func currentModpackVersion(server *storage.Server, cfg *storage.ServerConfig) string {
	if cfg == nil {
		return ""
	}
	switch server.ModLoader {
	case storage.ModLoaderAutoCurseForge:
		if cfg.CFFileID != nil && *cfg.CFFileID != "" {
			return *cfg.CFFileID
		}
		if cfg.CFPageURL != nil {
			_, v := splitCurseForgePageURL(*cfg.CFPageURL)
			return v
		}
	case storage.ModLoaderModrinth:
		if cfg.ModrinthVersion != nil && *cfg.ModrinthVersion != "" {
			return *cfg.ModrinthVersion
		}
		if cfg.ModrinthModpack != nil {
			_, v := splitModrinthProjectSpec(*cfg.ModrinthModpack)
			return v
		}
	}
	return ""
}

// splitCurseForgePageURL splits ".../modpacks/x/files/123" into base URL and file ID.
func splitCurseForgePageURL(u string) (string, string) {
	u = strings.TrimRight(u, "/")
	if i := strings.Index(u, "/files/"); i >= 0 {
		return u[:i], strings.Trim(u[i+len("/files/"):], "/")
	}
	return u, ""
}

// splitModrinthProjectSpec splits the legacy "project:version" format.
// URLs and local file paths are returned unchanged.
func splitModrinthProjectSpec(spec string) (string, string) {
	if strings.Contains(spec, "://") || strings.HasSuffix(spec, ".mrpack") {
		return spec, ""
	}
	if i := strings.Index(spec, ":"); i > 0 {
		return spec[:i], spec[i+1:]
	}
	return spec, ""
}

// reconcileModpackPin is run before a server starts. It fixes configs that use
// the legacy "project:version" Modrinth format, and pins servers that have
// auto-update turned off but are not pinned yet (for example because the
// newest version could not be looked up when they were created). Returns true
// when the server config changed and the container must be recreated.
func (s *ServerService) reconcileModpackPin(ctx context.Context, server *storage.Server) bool {
	if server.ModLoader != storage.ModLoaderAutoCurseForge && server.ModLoader != storage.ModLoaderModrinth {
		return false
	}
	cfg, err := s.store.GetServerConfig(ctx, server.ID)
	if err != nil || cfg == nil {
		return false
	}
	changed := false

	// Legacy Modrinth "project:version" spec is not understood by itzg
	if server.ModLoader == storage.ModLoaderModrinth && cfg.ModrinthModpack != nil {
		if project, version := splitModrinthProjectSpec(*cfg.ModrinthModpack); version != "" {
			cfg.ModrinthModpack = &project
			if cfg.ModrinthVersion == nil || *cfg.ModrinthVersion == "" {
				cfg.ModrinthVersion = &version
			}
			cfg.ModrinthModpackVersionType = nil
			changed = true
		}
	}

	if server.DisableModpackAutoUpdate && currentModpackVersion(server, cfg) == "" {
		if mp := s.findServerModpack(ctx, server, cfg); supportsModpackVersions(mp) {
			if installed := installedModpackVersion(server.DataPath, mp.Indexer); installed != "" {
				applyModpackConfig(server, cfg, mp, installed)
				s.fillCurseForgeAPIKey(ctx, server, cfg)
				server.ModpackID = mp.ID
				server.ModpackVersionID = installed
				changed = true
				s.log.Info("Pinned modpack for server %s to installed version %s (auto-update is off)", server.ID, installed)
			}
		}
	}

	if !changed {
		return false
	}
	if err := s.store.UpdateServerConfig(ctx, cfg); err != nil {
		s.log.Error("Failed to save modpack pin for server %s: %v", server.ID, err)
		return false
	}
	if err := s.store.UpdateServer(ctx, server); err != nil {
		s.log.Error("Failed to save server %s after modpack pin: %v", server.ID, err)
	}
	return true
}

// applyModpackPinBeforeStart runs reconcileModpackPin and, when the config
// changed, removes the old container so the start path creates a new one with
// the pinned settings.
func (s *ServerService) applyModpackPinBeforeStart(ctx context.Context, server *storage.Server) {
	if !s.reconcileModpackPin(ctx, server) || server.ContainerID == "" {
		return
	}
	if _, err := s.docker.StopContainer(ctx, server.ContainerID); err != nil {
		s.log.Error("Failed to stop container before applying modpack pin: %v", err)
	}
	if err := s.docker.RemoveContainer(ctx, server.ContainerID); err != nil {
		s.log.Error("Failed to remove container before applying modpack pin: %v", err)
		return
	}
	server.ContainerID = ""
	if err := s.store.UpdateServer(ctx, server); err != nil {
		s.log.Error("Failed to clear container ID after modpack pin: %v", err)
	}
}

// fillCurseForgeAPIKey copies the panel's CurseForge API key into a server's
// config when the server has none. Servers created before the key was set
// would otherwise depend on the image's built-in key (missing on Java 8 images).
func (s *ServerService) fillCurseForgeAPIKey(ctx context.Context, server *storage.Server, cfg *storage.ServerConfig) {
	if server.ModLoader != storage.ModLoaderAutoCurseForge {
		return
	}
	if (cfg.CFAPIKey != nil && *cfg.CFAPIKey != "") || (cfg.CFAPIKeyFile != nil && *cfg.CFAPIKeyFile != "") {
		return
	}
	global, _, err := s.store.GetGlobalSettings(ctx)
	if err != nil || global == nil || global.CFAPIKey == nil || *global.CFAPIKey == "" {
		return
	}
	key := *global.CFAPIKey
	cfg.CFAPIKey = &key
}
