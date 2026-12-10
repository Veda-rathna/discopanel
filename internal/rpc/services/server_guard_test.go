package services

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"connectrpc.com/connect"
	"github.com/nickheyer/discopanel/internal/auth"
	storage "github.com/nickheyer/discopanel/internal/db"
	"github.com/nickheyer/discopanel/internal/rbac"
	v1 "github.com/nickheyer/discopanel/pkg/proto/discopanel/v1"
)

// fakePerms grants settings/update only to the "admin" role.
type fakePerms struct{ err error }

func (f fakePerms) Enforce(roles []string, resource, action, _ string) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	for _, r := range roles {
		if r == "admin" && resource == rbac.ResourceSettings && action == rbac.ActionUpdate {
			return true, nil
		}
	}
	return false, nil
}

func ctxWithRoles(roles ...string) context.Context {
	return auth.WithUser(context.Background(), &auth.AuthenticatedUser{ID: "u", Username: "u", Roles: roles})
}

func TestDockerOverridePermission(t *testing.T) {
	dangerous := &v1.DockerOverrides{Privileged: true, Volumes: []*v1.VolumeMount{{Source: "/", Target: "/host"}}}
	operator := ctxWithRoles("user")
	admin := ctxWithRoles("admin")

	if err := requireDockerOverridePermission(operator, fakePerms{}, nil, nil); err != nil {
		t.Fatalf("no overrides must be allowed: %v", err)
	}
	if err := requireDockerOverridePermission(operator, fakePerms{}, nil, &v1.DockerOverrides{}); err != nil {
		t.Fatalf("empty overrides must be allowed: %v", err)
	}
	err := requireDockerOverridePermission(operator, fakePerms{}, nil, dangerous)
	if connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("operator setting privileged overrides: got %v", err)
	}
	// Re-sending unchanged overrides (the UI does this on every save) is fine
	if err := requireDockerOverridePermission(operator, fakePerms{}, dangerous, dangerous); err != nil {
		t.Fatalf("unchanged overrides must be allowed: %v", err)
	}
	// Removing overrides is still a change and needs the permission
	if err := requireDockerOverridePermission(operator, fakePerms{}, dangerous, &v1.DockerOverrides{}); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("operator removing overrides: got %v", err)
	}
	if err := requireDockerOverridePermission(admin, fakePerms{}, nil, dangerous); err != nil {
		t.Fatalf("admin must be allowed: %v", err)
	}
	// Fail closed on enforcer errors and missing user
	if err := requireDockerOverridePermission(admin, fakePerms{err: errors.New("boom")}, nil, dangerous); err == nil {
		t.Fatal("enforcer error must deny")
	}
	if err := requireDockerOverridePermission(context.Background(), fakePerms{}, nil, dangerous); err == nil {
		t.Fatal("missing user must deny")
	}
}

func TestSafeServerDataDir(t *testing.T) {
	dataDir := t.TempDir()
	serverDir := filepath.Join(dataDir, "servers", "world_1")
	if err := os.MkdirAll(serverDir, 0o755); err != nil {
		t.Fatal(err)
	}

	if got, err := safeServerDataDir(dataDir, &storage.Server{DataPath: serverDir}); err != nil || got != serverDir {
		t.Fatalf("valid server dir rejected: %q %v", got, err)
	}
	for _, bad := range []string{"", dataDir, filepath.Join(dataDir, "servers"), filepath.Join(dataDir, "servers", ".."), "/", filepath.Join(dataDir, "discopanel.db")} {
		if _, err := safeServerDataDir(dataDir, &storage.Server{DataPath: bad}); err == nil {
			t.Errorf("deletion of %q must be refused", bad)
		}
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(dataDir, "servers", "link")
		if err := os.Symlink(t.TempDir(), link); err != nil {
			t.Fatal(err)
		}
		if _, err := safeServerDataDir(dataDir, &storage.Server{DataPath: link}); err == nil {
			t.Error("symlinked server dir must not be deleted")
		}
	}
}
