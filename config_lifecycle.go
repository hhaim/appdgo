package appdgo

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"

	"appdgo/internal/storage"
)

func sameConfig(a, b json.RawMessage) bool {
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
}
func prepareConfig(fn func(json.RawMessage) (func(), error), raw json.RawMessage) (apply func(), err error) {
	defer func() {
		if recover() != nil {
			apply = nil
			err = errors.New("app configuration preparation panicked")
		}
	}()
	apply, err = fn(append(json.RawMessage(nil), raw...))
	if err == nil && apply == nil {
		err = errors.New("app configuration preparation returned no installer")
	}
	return
}
func installConfig(apply func()) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("app configuration installer panicked")
		}
	}()
	apply()
	return nil
}
func (r *Runtime) instanceOperationResult(operation, id string) {
	a := r.instances[id]
	applied := int64(0)
	if app := r.apps[id]; app != nil {
		applied = app.appliedRevision
	}
	op := r.operations[operation]
	op.Result, _ = json.Marshal(map[string]any{"instance_id": id, "saved_revision": a.Revision, "applied_revision": applied, "restart_required": a.Enabled && applied != a.Revision})
	r.operations[operation] = op
}

// RestartInstance replaces only this saved, enabled instance. It does not write
// a new configuration revision. Readiness is reported separately from admission.
func (r *Runtime) RestartInstance(ctx context.Context, id string, expected int64) (string, error) {
	v, err := r.call(ctx, func() (any, error) {
		if r.instancePending[id] {
			return nil, ErrBusy
		}
		a, ok := r.instances[id]
		if !ok {
			return nil, ErrNotFound
		}
		if expected != a.Revision {
			return nil, storage.ErrConflict
		}
		if !a.Enabled {
			return nil, errors.New("enable this app before restarting it")
		}
		spec, err := r.buildInstance(a)
		if err != nil {
			return nil, err
		}
		if err = r.instanceCapacity(a, spec); err != nil {
			return nil, err
		}
		operation, err := r.newOperation("restart_app_instance")
		if err != nil {
			return nil, err
		}
		before := r.entityIDs()
		if err = r.installInstance(a, spec); err != nil {
			r.finish(operation, "failed", err.Error())
			return operation, nil
		}
		r.refreshAppSubscriptions(before)
		r.instanceOperationResult(operation, id)
		if app := r.apps[id]; app != nil && app.err != "" {
			r.finish(operation, "failed", app.err)
		} else {
			r.finish(operation, "completed", "")
		}
		return operation, nil
	})
	if err != nil {
		return "", err
	}
	return v.(string), nil
}
