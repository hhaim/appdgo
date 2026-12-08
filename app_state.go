package appdgo

import (
	"database/sql"
	"encoding/json"
	"errors"

	"appdgo/internal/storage"
)

// LoadAppState reads the configured instance's last committed state using the
// SQLite worker. A missing row returns nil state with no error.
func (c *AppContext) LoadAppState(done func(*AppContext, json.RawMessage, error)) error {
	if err := c.check(); err != nil {
		return err
	}
	r, owner, generation := c.runtime, c.owner, c.generation
	if _, ok := r.instances[owner]; !ok || done == nil {
		return errors.New("app state requires a configured instance and load callback")
	}
	id := r.id("load-app-state")
	job := storage.Job{ID: id, Run: func(db *sql.DB) (any, error) {
		var payload string
		err := db.QueryRow(`SELECT payload_json FROM app_state WHERE app_id=?`, owner).Scan(&payload)
		if errors.Is(err, sql.ErrNoRows) {
			return json.RawMessage(nil), nil
		}
		return json.RawMessage(payload), err
	}}
	select {
	case r.dbJobs <- job:
		r.dbCallbacks[id] = func(result storage.Result) {
			if !r.ownerDispatchReady(owner) || !r.validOwner(owner, generation) {
				return
			}
			r.invoke(owner, generation, func(ctx *AppContext) {
				if result.Err != nil {
					done(ctx, nil, errors.New("SQLite app state read failed"))
					return
				}
				done(ctx, result.Value.(json.RawMessage), nil)
			})
		}
		return nil
	default:
		return ErrBusy
	}
}

// SaveAppState replaces the configured instance's state after a durable SQLite
// commit. State is private to the instance and is deleted with the instance.
func (c *AppContext) SaveAppState(payload json.RawMessage, done Completion) (OperationHandle, error) {
	if err := c.check(); err != nil {
		return "", err
	}
	r, owner := c.runtime, c.owner
	if _, ok := r.instances[owner]; !ok || len(payload) > 16*1024 || !json.Valid(payload) {
		return "", errors.New("app state requires a configured instance and valid JSON up to 16 KiB")
	}
	value := string(payload)
	id, err := r.persist("save_app_state", func(db *sql.DB) (any, error) {
		_, err := db.Exec(`INSERT INTO app_state(app_id,payload_json) VALUES(?,?)
ON CONFLICT(app_id) DO UPDATE SET payload_json=excluded.payload_json`, owner, value)
		return nil, err
	}, func(storage.Result) {})
	if err != nil {
		return "", err
	}
	if done != nil {
		r.completions[id] = completionRecord{owner, c.generation, done}
	}
	return OperationHandle(id), nil
}
