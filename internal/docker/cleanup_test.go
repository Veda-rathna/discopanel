package docker

import "testing"

func TestClassifyOrphan(t *testing.T) {
	known := KnownOwners{
		ContainerIDs: map[string]bool{"tracked": true},
		ServerIDs:    map[string]bool{"srv-1": true},
		ModuleIDs:    map[string]bool{"mod-1": true},
	}
	cases := []struct {
		name   string
		mode   OrphanCleanupMode
		id     string
		state  string
		labels map[string]string
		want   OrphanDecision
	}{
		{"tracked container is kept", OrphanCleanupSafe, "tracked", "exited", nil, OrphanKeepTracked},
		{"known server, stale id: kept even when stopped", OrphanCleanupSafe, "x", "exited", map[string]string{"discopanel.server.id": "srv-1"}, OrphanKeepOwned},
		{"known module, stale id: kept", OrphanCleanupSafe, "x", "exited", map[string]string{"discopanel.module.id": "mod-1"}, OrphanKeepOwned},
		{"unknown but running: kept", OrphanCleanupSafe, "x", "running", map[string]string{"discopanel.server.id": "gone"}, OrphanKeepRunning},
		{"unknown but restarting: kept", OrphanCleanupSafe, "x", "restarting", nil, OrphanKeepRunning},
		{"unknown and stopped: removed", OrphanCleanupSafe, "x", "exited", map[string]string{"discopanel.server.id": "gone"}, OrphanRemove},
		{"cleanup off: never removed", OrphanCleanupOff, "x", "exited", map[string]string{"discopanel.server.id": "gone"}, OrphanKeepDisabled},
	}
	for _, c := range cases {
		if got := ClassifyOrphan(c.mode, known, c.id, c.state, c.labels); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

func TestClassifyOrphanEmptyDatabaseNeverRemovesRunning(t *testing.T) {
	// Even with an empty database (e.g. the wrong database file was mounted)
	// running containers must survive.
	empty := KnownOwners{ContainerIDs: map[string]bool{}, ServerIDs: map[string]bool{}, ModuleIDs: map[string]bool{}}
	if got := ClassifyOrphan(OrphanCleanupSafe, empty, "x", "running", map[string]string{"discopanel.server.id": "a"}); got != OrphanKeepRunning {
		t.Fatalf("got %v", got)
	}
}
