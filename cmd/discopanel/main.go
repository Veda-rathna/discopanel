package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/nickheyer/discopanel/internal/command"
	"github.com/nickheyer/discopanel/internal/config"
	storage "github.com/nickheyer/discopanel/internal/db"
	"github.com/nickheyer/discopanel/internal/docker"
	"github.com/nickheyer/discopanel/internal/events"
	"github.com/nickheyer/discopanel/internal/metrics"
	"github.com/nickheyer/discopanel/internal/module"
	"github.com/nickheyer/discopanel/internal/proxy"
	"github.com/nickheyer/discopanel/internal/rpc"
	"github.com/nickheyer/discopanel/internal/scheduler"
	"github.com/nickheyer/discopanel/internal/serverlock"
	"github.com/nickheyer/discopanel/pkg/files"
	"github.com/nickheyer/discopanel/pkg/logger"
	v1 "github.com/nickheyer/discopanel/pkg/proto/discopanel/v1"
)

func main() {
	var configPath = flag.String("config", "./config.yaml", "Path to configuration file")
	flag.Parse()

	// Load configuration
	cfg, err := config.Load(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to load configuration: %v\n", err)
		os.Exit(1)
	}

	// Init logger
	logConfig := &logger.Config{
		Enabled:    cfg.Logging.Enabled,
		FilePath:   cfg.Logging.FilePath,
		MaxSize:    cfg.Logging.MaxSize,
		MaxBackups: cfg.Logging.MaxBackups,
		MaxAge:     cfg.Logging.MaxAge,
		Compress:   cfg.Logging.Compress,
	}
	log := logger.NewWithConfig(logConfig)
	defer log.Close()

	// Create required directories
	dirs := []string{
		cfg.Storage.DataDir,
		cfg.Storage.BackupDir,
		cfg.Storage.TempDir,
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0755); err != nil {
			log.Fatal("Failed to create directory %s: %v", dir, err)
		}
	}

	// Initialize storage w/ migrations and seeding
	store, err := storage.NewSQLiteStore(cfg)
	if err != nil {
		log.Fatal("Failed to initialize storage: %v", err)
	}
	defer store.Close()

	ctx := context.Background()

	log.Info("DiscoPanel %s starting (data_dir=%s, database=%s, backups=%s, temp=%s)",
		appVersion(), cfg.Storage.DataDir, cfg.Database.Path, cfg.Storage.BackupDir, cfg.Storage.TempDir)

	// Configure how panel paths map to Docker host paths for bind mounts
	if warn := docker.ConfigurePathMapping(cfg.Storage.DataDir, cfg.Storage.HostDataPath); warn != "" {
		log.Warn("%s", warn)
	}
	if cfg.Storage.HostDataPath != "" {
		log.Info("Bind mounts: panel path %s is %s on the Docker host", cfg.Storage.DataDir, cfg.Storage.HostDataPath)
	}

	// Initialize Docker client with configuration
	dockerClient, err := docker.NewClient(cfg.Docker.Host, log, docker.ClientConfig{
		APIVersion:  cfg.Docker.Version,
		NetworkName: cfg.Docker.NetworkName,
		RegistryURL: cfg.Docker.RegistryURL,
		DNS:         cfg.Docker.DNS,
		Labels:      cfg.Docker.Labels,
		StopTimeout: cfg.Docker.StopTimeout,
	})
	if err != nil {
		log.Fatal("Failed to initialize Docker client: %v", err)
	}
	defer dockerClient.Close()

	// Ensure Docker network exists
	if err := dockerClient.EnsureNetwork(); err != nil {
		log.Error("Failed to ensure Docker network: %v", err)
	}

	// Clean up orphaned containers on startup. Only when BOTH lists were read
	// successfully: with a failed read every container would look orphaned.
	log.Info("Checking for orphaned containers...")
	servers, srvErr := store.ListServers(ctx)
	if srvErr != nil {
		log.Error("Failed to list servers: %v", srvErr)
	}
	modules, modErr := store.ListModules(ctx)
	if modErr != nil {
		log.Error("Failed to list modules: %v", modErr)
	}

	if srvErr != nil || modErr != nil {
		log.Warn("Skipping orphaned container cleanup because the database could not be read")
	} else {
		known := docker.KnownOwners{
			ContainerIDs: make(map[string]bool),
			ServerIDs:    make(map[string]bool),
			ModuleIDs:    make(map[string]bool),
		}
		for _, server := range servers {
			known.ServerIDs[server.ID] = true
			if server.ContainerID != "" {
				known.ContainerIDs[server.ContainerID] = true
			}
		}
		for _, module := range modules {
			known.ModuleIDs[module.ID] = true
			if module.ContainerID != "" {
				known.ContainerIDs[module.ContainerID] = true
			}
		}
		mode := docker.OrphanCleanupMode(cfg.Docker.CleanupOrphans)
		if err := dockerClient.CleanupOrphanedContainers(ctx, mode, known, log); err != nil {
			log.Error("Failed to check for orphaned containers: %v", err)
		}
	}

	// Warn early about server directories the panel cannot see; starting such
	// a server is refused rather than run with an empty world.
	for _, server := range servers {
		if server.DataPath == "" {
			continue
		}
		if !files.IsWithinDir(cfg.Storage.DataDir, server.DataPath) {
			log.Warn("Server %q data path %s is outside storage.data_dir (%s); check your data directory configuration", server.Name, server.DataPath, cfg.Storage.DataDir)
		}
		if _, err := os.Stat(server.DataPath); err != nil {
			log.Warn("Server %q data directory %s is not accessible: %v", server.Name, server.DataPath, err)
		}
	}

	// Load proxy configuration from database
	proxyConfig, isNew, err := store.GetProxyConfig(ctx)
	if err != nil {
		log.Warn("Failed to load proxy config from database, using file config: %v", err)
	} else {
		if isNew {
			proxyConfig.Enabled = cfg.Proxy.Enabled
			proxyConfig.BaseURL = cfg.Proxy.BaseURL
			err = store.SaveProxyConfig(ctx, proxyConfig)
			if err != nil {
				log.Error("Failed to set proxy configs from startup configuration values: %v", err)
			}
		} else {
			cfg.Proxy.Enabled = proxyConfig.Enabled
			cfg.Proxy.BaseURL = proxyConfig.BaseURL
		}

		// Load listeners and build ports array
		listeners, err := store.GetProxyListeners(ctx)
		if err == nil && len(listeners) > 0 {
			listenPorts := make([]int, 0, len(listeners))
			for _, l := range listeners {
				if l.Enabled {
					listenPorts = append(listenPorts, l.Port)
				}
			}
			if len(listenPorts) > 0 {
				cfg.Proxy.ListenPorts = listenPorts
				cfg.Proxy.ListenPort = listenPorts[0]
			}
		}

		log.Info("Loaded proxy configuration from database: enabled=%v, base_url=%v, listeners=%d",
			cfg.Proxy.Enabled, cfg.Proxy.BaseURL, len(cfg.Proxy.ListenPorts))
	}

	// Initialize proxy manager
	proxyManager := proxy.NewManager(store, cfg, log)

	// Start proxy if enabled
	if err := proxyManager.Start(); err != nil {
		log.Error("Failed to start proxy manager: %v", err)
	}
	defer proxyManager.Stop()

	// Initialize command sender
	sender := command.NewSender(store, cfg, dockerClient)

	// Initialize the central event bus
	eventBus := events.NewBus(log)

	// Initialize metrics collector
	metricsCollector := metrics.NewCollector(store, dockerClient, sender, cfg, eventBus, log)

	// Initialize task scheduler
	taskScheduler := scheduler.NewScheduler(store, dockerClient, sender, cfg, metricsCollector, log, scheduler.Config{
		CheckInterval: time.Duration(cfg.Docker.SyncInterval) * time.Second, // Use same interval as container status monitor
	})

	// Start the scheduler
	if err := taskScheduler.Start(); err != nil {
		log.Error("Failed to start task scheduler: %v", err)
	}
	defer taskScheduler.Stop()

	// Initialize builtin module templates
	if err := module.InitBuiltinTemplates(store); err != nil {
		log.Error("Failed to initialize builtin module templates: %v", err)
	}

	// Initialize module manager
	moduleManager := module.NewManager(store, dockerClient, sender, cfg, proxyManager, log)
	if err := moduleManager.Start(); err != nil {
		log.Error("Failed to start module manager: %v", err)
	}
	defer moduleManager.Stop()

	// Register event consumers on the event bus - EVENT CONSUMERS REGISTER HERE...
	eventBus.Subscribe(moduleManager.HandleServerEvent)
	eventBus.Subscribe(taskScheduler.HandleServerEvent)

	// Start the metrics collector now that consumers are subscribed
	if err := metricsCollector.Start(); err != nil {
		log.Error("Failed to start metrics collector: %v", err)
	}
	defer metricsCollector.Stop()

	// Initialize RPC server with full configuration
	rpcServer, err := rpc.NewServer(store, dockerClient, sender, cfg, proxyManager, taskScheduler, metricsCollector, moduleManager, eventBus, log)
	if err != nil {
		log.Fatal("Failed to initialize API server: %v", err)
	}

	// Print recovery key
	if key := rpcServer.RecoveryKey(); key != "" {
		fmt.Fprintf(os.Stderr, "\n═══════════════════════════════════════════════════════════════════════\n")
		fmt.Fprintf(os.Stderr, "RECOVERY KEY (use to reset panel access if locked out)\n")
		fmt.Fprintf(os.Stderr, "%s\n", key)
		fmt.Fprintf(os.Stderr, "═══════════════════════════════════════════════════════════════════════\n\n")
		keyPath := filepath.Join(cfg.Storage.DataDir, "recovery.key")
		if err := os.WriteFile(keyPath, []byte(key), 0600); err != nil {
			log.Error("Failed to write recovery key file: %v", err)
		}
	}

	// Auto-start servers that have auto_start enabled
	log.Info("Checking for servers with auto-start enabled...")
	autoStartServers, err := store.ListServers(ctx)
	if err != nil {
		log.Warn("Failed to auto-start server instances due to error: %v", err)
	}

	for i := range autoStartServers {
		if autoStartServers[i].AutoStart && !autoStartServers[i].Detached {
			server := autoStartServers[i]
			log.Info("Auto-starting server: %s", server.Name)
			go func() {
				// Wait a moment for everything to initialize
				time.Sleep(2 * time.Second)

				unlock, err := serverlock.Lock(ctx, server.ID)
				if err != nil {
					return
				}
				defer unlock()

				if server.ContainerID == "" {
					log.Warn("Auto-start server %s has no container yet; start it once from the panel to create one", server.Name)
					return
				}

				status, err := dockerClient.GetContainerStatus(ctx, server.ContainerID)
				if err != nil {
					log.Error("Failed to find existing container for auto-start server %s: %v", server.Name, err)
					return
				}

				if status == storage.StatusStopped {
					// Start the container
					if err := dockerClient.StartContainer(ctx, server.ContainerID); err != nil {
						log.Error("Failed to start container for auto-start server %s: %v", server.Name, err)
						if uerr := store.UpdateServerStatus(ctx, server.ID, storage.StatusError); uerr != nil {
							log.Error("Failed to record error status for %s: %v", server.Name, uerr)
						}
						return
					}
				} else if err := rpcServer.StartLogStreaming(server.ContainerID); err != nil {
					// Already running (e.g. restart policy): attach log streaming
					log.Error("Failed to start log streaming for auto-started server %s: %v", server.Name, err)
				}

				// Record status without overwriting any other field
				now := time.Now()
				newStatus := storage.StatusStarting
				if status == storage.StatusRunning {
					newStatus = storage.StatusRunning
				}
				if err := store.UpdateServerFields(ctx, server.ID, map[string]any{
					"status":       newStatus,
					"last_started": &now,
				}); err != nil {
					log.Error("Failed to update auto-start server %s: %v", server.Name, err)
				}

				// Update proxy route if enabled
				if server.ProxyHostname != "" {
					server.Status = newStatus
					if err := proxyManager.UpdateServerRoute(server); err != nil {
						log.Error("Failed to update proxy route for auto-started server %s: %v", server.Name, err)
					}
				}

				log.Info("Successfully auto-started server: %s", server.Name)

				// Emit the server-start event
				eventBus.Emit(ctx, events.Event{
					Type:     v1.TriggeredEventType_TRIGGERED_EVENT_TYPE_SERVER_START,
					ServerID: server.ID,
				})
			}()
		}
	}

	// Clean expired sessions on startup, then periodically
	if err := store.CleanExpiredSessions(ctx); err != nil {
		log.Error("Failed to clean expired sessions on startup: %v", err)
	}
	stopSessionCleanup := make(chan struct{})
	go func() {
		ticker := time.NewTicker(1 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if err := store.CleanExpiredSessions(context.Background()); err != nil {
					log.Error("Failed to clean expired sessions: %v", err)
				}
			case <-stopSessionCleanup:
				return
			}
		}
	}()

	// Start container status monitor. It only ever writes the status column, so
	// it can't overwrite settings that an administrator changes concurrently.
	stopMonitor := make(chan struct{})
	go func() {
		ticker := time.NewTicker(time.Duration(cfg.Docker.SyncInterval) * time.Second)
		defer ticker.Stop()

		lastErr := map[string]string{}
		for {
			select {
			case <-ticker.C:
				syncCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				servers, err := store.ListServers(syncCtx)
				if err != nil {
					log.Error("Status monitor: failed to list servers: %v", err)
					cancel()
					continue
				}

				for _, server := range servers {
					if server.ContainerID == "" {
						continue
					}
					status, err := dockerClient.GetContainerStatus(syncCtx, server.ContainerID)
					if err != nil {
						// Log once per distinct error to avoid flooding the log
						if lastErr[server.ID] != err.Error() {
							log.Warn("Status monitor: cannot inspect container for server %s: %v", server.Name, err)
							lastErr[server.ID] = err.Error()
						}
						continue
					}
					delete(lastErr, server.ID)
					if server.Status == status {
						continue
					}
					// A user action owns the server right now; check again next tick
					unlock, ok := serverlock.TryLock(server.ID)
					if !ok {
						continue
					}
					oldStatus := server.Status
					if err := store.UpdateServerStatus(syncCtx, server.ID, status); err != nil {
						if !errors.Is(err, storage.ErrServerNotFound) {
							log.Error("Failed to update server status: %v", err)
						}
						unlock()
						continue
					}
					log.Debug("Server %s status %s -> %s", server.Name, oldStatus, status)
					server.Status = status
					// Update proxy route if status changed and server has proxy configured
					if server.ProxyHostname != "" {
						if err := proxyManager.UpdateServerRoute(server); err != nil {
							log.Error("Failed to update proxy route for %s: %v", server.Name, err)
						}
					}
					unlock()
				}
				cancel()
			case <-stopMonitor:
				return
			}
		}
	}()

	// Setup HTTP server
	srv := &http.Server{
		Addr:         fmt.Sprintf("%s:%s", cfg.Server.Host, cfg.Server.Port),
		Handler:      rpcServer.Handler(),
		ReadTimeout:  time.Duration(cfg.Server.ReadTimeout) * time.Second,
		WriteTimeout: time.Duration(cfg.Server.WriteTimeout) * time.Second,
		IdleTimeout:  time.Duration(cfg.Server.IdleTimeout) * time.Second,
	}

	// Start server in goroutine
	go func() {
		log.Info("Starting DiscoPanel on %s:%s", cfg.Server.Host, cfg.Server.Port)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatal("Failed to start server: %v", err)
		}
	}()

	// Wait for interrupt signal
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, os.Interrupt, syscall.SIGTERM)
	<-quit

	log.Info("Shutting down server...")
	close(stopSessionCleanup)

	// Stop accepting new requests first (short grace for in-flight requests)
	httpCtx, httpCancel := context.WithTimeout(context.Background(), 15*time.Second)
	if err := srv.Shutdown(httpCtx); err != nil {
		log.Error("HTTP server forced to shutdown: %v", err)
	}
	httpCancel()
	close(stopMonitor)

	// Stop managed (non-detached) servers in parallel, giving each the full
	// configured stop timeout to save its world. NOTE: the service manager
	// (systemd TimeoutStopSec / compose stop_grace_period) must allow at least
	// docker.stop_timeout + 30s, or DiscoPanel itself is killed first.
	stopBudget := time.Duration(cfg.Docker.StopTimeout+45) * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), stopBudget)
	defer cancel()

	log.Info("Checking for managed containers...")
	managedServers, lsErr := store.ListServers(ctx)
	if lsErr != nil {
		log.Error("Unable to list managed containers prior to shutdown: %v", lsErr)
	}

	var wg sync.WaitGroup
	for _, server := range managedServers {
		if server.Detached {
			log.Info("Skipping shutdown of detached server: %s", server.Name)
			continue
		}
		if server.ContainerID == "" || (server.Status != storage.StatusRunning && server.Status != storage.StatusStarting && server.Status != storage.StatusUnhealthy) {
			continue
		}
		wg.Add(1)
		go func(server *storage.Server) {
			defer wg.Done()
			log.Info("Stopping managed container for server: %s", server.Name)
			if _, err := dockerClient.StopContainer(ctx, server.ContainerID); err != nil {
				log.Error("Failed to stop container %s: %v", server.ContainerID, err)
				return
			}
			log.Info("Server %s stopped", server.Name)
		}(server)
	}
	wg.Wait()

	log.Info("Server stopped")
}

// appVersion returns the build version (APP_VERSION env in the image).
func appVersion() string {
	if v := os.Getenv("APP_VERSION"); v != "" {
		return v
	}
	return "dev"
}
