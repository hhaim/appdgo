package appdgo

import (
	"appdgo/internal/storage"
	"context"
	"database/sql"
	"sync"
)

// BlockSystemTestStorage holds the storage worker ahead of a transaction without
// relying on SQLite lock-upgrade timing. It never blocks G1 and is test-only.
func (r *Runtime) BlockSystemTestStorage(ctx context.Context) (func(), error) {
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	_, err := r.call(ctx, func() (any, error) {
		return r.persist("test_storage_barrier", func(*sql.DB) (any, error) {
			close(started)
			select {
			case <-release:
			case <-r.ctx.Done():
			}
			return nil, nil
		}, func(storage.Result) {})
	})
	if err != nil {
		unblock()
		return nil, err
	}
	select {
	case <-started:
		return unblock, nil
	case <-ctx.Done():
		unblock()
		return nil, ctx.Err()
	}
}
