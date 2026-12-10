package services

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"connectrpc.com/connect"
	"github.com/nickheyer/discopanel/internal/auth"
	storage "github.com/nickheyer/discopanel/internal/db"
	"github.com/nickheyer/discopanel/internal/rbac"
	"github.com/nickheyer/discopanel/internal/serverlock"
	"github.com/nickheyer/discopanel/pkg/files"
	v1 "github.com/nickheyer/discopanel/pkg/proto/discopanel/v1"
	"google.golang.org/protobuf/proto"
)

// lockServer serialises lifecycle/configuration operations on one server. See
// package serverlock. The returned function releases the lock.
func lockServer(ctx context.Context, serverID string) (func(), error) {
	unlock, err := serverlock.Lock(ctx, serverID)
	if err != nil {
		return nil, connect.NewError(connect.CodeDeadlineExceeded, errors.New("another operation on this server is still in progress; try again shortly"))
	}
	return unlock, nil
}

// PermissionChecker is the subset of the RBAC enforcer used by services for
// checks that depend on the request body rather than only the procedure.
type PermissionChecker interface {
	Enforce(roles []string, resource, action, objectID string) (bool, error)
}

// isEmptyOverrides reports whether overrides set nothing at all.
func isEmptyOverrides(o *v1.DockerOverrides) bool {
	return o == nil || proto.Size(o) == 0
}

// requireDockerOverridePermission enforces that only users allowed to change
// global panel settings can set or change a server's Docker overrides.
//
// Docker overrides can bind-mount host paths, run privileged containers, add
// capabilities, map devices or switch to host networking: anyone who can set
// them can take over the Docker host. "servers:update" is routinely granted to
// per-server operators, so it is not sufficient on its own.
func requireDockerOverridePermission(ctx context.Context, checker PermissionChecker, current, requested *v1.DockerOverrides) error {
	if isEmptyOverrides(requested) && isEmptyOverrides(current) {
		return nil
	}
	if proto.Equal(current, requested) {
		return nil // unchanged (the UI re-sends existing overrides on every save)
	}
	user := auth.GetUserFromContext(ctx)
	if user == nil || checker == nil {
		return connect.NewError(connect.CodePermissionDenied, errors.New("changing Docker overrides requires settings/update permission"))
	}
	allowed, err := checker.Enforce(user.Roles, rbac.ResourceSettings, rbac.ActionUpdate, "*")
	if err != nil {
		return connect.NewError(connect.CodeInternal, errors.New("authorization check failed"))
	}
	if !allowed {
		return connect.NewError(connect.CodePermissionDenied, errors.New("changing Docker overrides requires settings/update permission (they grant host-level access)"))
	}
	return nil
}

// safeServerDataDir validates that a server data path may be removed: it must
// be a real directory strictly inside <data_dir>/servers. This protects
// against deleting the data root, the database directory, or anything outside
// the panel's storage if a record holds an unexpected path.
func safeServerDataDir(dataDir string, server *storage.Server) (string, error) {
	if server.DataPath == "" {
		return "", fmt.Errorf("server has no data path")
	}
	serversRoot := filepath.Join(dataDir, "servers")
	clean := filepath.Clean(server.DataPath)
	if !files.IsWithinDir(serversRoot, clean) || clean == filepath.Clean(serversRoot) {
		return "", fmt.Errorf("data path %s is not inside %s", clean, serversRoot)
	}
	info, err := os.Lstat(clean)
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("data path %s is a symlink", clean)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("data path %s is not a directory", clean)
	}
	return clean, nil
}
