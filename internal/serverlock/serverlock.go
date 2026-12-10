// Package serverlock serialises lifecycle operations (start, stop, restart,
// recreate, update, delete, modpack changes) on the same Minecraft server.
//
// Without it, two administrators (or an administrator and a scheduled task)
// acting on one server at the same time can create two containers, remove a
// container another request just created, or overwrite each other's database
// changes. Operations on different servers still run in parallel.
package serverlock

import (
	"context"
	"sync"
)

type entry struct {
	ch   chan struct{} // buffered(1): holding the token == holding the lock
	refs int
}

var (
	mu    sync.Mutex
	locks = map[string]*entry{}
)

func acquireEntry(id string) *entry {
	mu.Lock()
	defer mu.Unlock()
	e, ok := locks[id]
	if !ok {
		e = &entry{ch: make(chan struct{}, 1)}
		locks[id] = e
	}
	e.refs++
	return e
}

func releaseEntry(id string, e *entry) {
	mu.Lock()
	defer mu.Unlock()
	e.refs--
	if e.refs == 0 {
		delete(locks, id)
	}
}

// Lock blocks until the lock for id is held or ctx is done. On success it
// returns an unlock function that must be called exactly once.
func Lock(ctx context.Context, id string) (func(), error) {
	e := acquireEntry(id)
	select {
	case e.ch <- struct{}{}:
		var once sync.Once
		return func() {
			once.Do(func() {
				<-e.ch
				releaseEntry(id, e)
			})
		}, nil
	case <-ctx.Done():
		releaseEntry(id, e)
		return nil, ctx.Err()
	}
}

// TryLock acquires the lock for id only if it is free right now.
func TryLock(id string) (func(), bool) {
	e := acquireEntry(id)
	select {
	case e.ch <- struct{}{}:
		var once sync.Once
		return func() {
			once.Do(func() {
				<-e.ch
				releaseEntry(id, e)
			})
		}, true
	default:
		releaseEntry(id, e)
		return nil, false
	}
}
