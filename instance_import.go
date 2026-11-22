package appdgo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"appdgo/internal/storage"
)

type InstanceImportEntry struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Enabled bool   `json:"enabled"`
	Action  string `json:"action"`
}

type InstanceImport struct {
	Entries     []InstanceImportEntry `json:"entries"`
	OperationID string                `json:"operation_id,omitempty"`
}

type instanceImportResult struct {
	CreatedIDs     []string `json:"created_ids"`
	SkippedIDs     []string `json:"skipped_ids"`
	ApplyFailedIDs []string `json:"apply_failed_ids,omitempty"`
}

// ImportInstances validates an append-only batch on the runtime owner. Preview
// returns the same plan without queuing any writes or starting any apps.
func (r *Runtime) ImportInstances(ctx context.Context, inputs []InstanceInput, preview bool) (InstanceImport, error) {
	if len(inputs) == 0 || len(inputs) > 256 {
		return InstanceImport{}, errors.New("provide between 1 and 256 instance definitions")
	}
	copies := make([]InstanceInput, len(inputs))
	for i, in := range inputs {
		copies[i] = in.copy()
	}
	v, err := r.call(ctx, func() (any, error) {
		return r.importInstances(copies, preview)
	})
	if err != nil {
		return InstanceImport{}, err
	}
	return v.(InstanceImport), nil
}

func (r *Runtime) importInstances(inputs []InstanceInput, preview bool) (InstanceImport, error) {
	plan := InstanceImport{Entries: make([]InstanceImportEntry, 0, len(inputs))}
	result := instanceImportResult{CreatedIDs: []string{}, SkippedIDs: []string{}}
	apps := make([]AppConfig, 0, len(inputs))
	specs := make(map[string]AppSpec, len(inputs))
	var enabled []AppSpec
	seen := make(map[string]bool, len(inputs))
	for i, in := range inputs {
		if !validInstanceID(in.ID) {
			return plan, fmt.Errorf("instances[%d] requires a valid instance ID", i+1)
		}
		if seen[in.ID] {
			return plan, fmt.Errorf("duplicate instance ID %q in the file", in.ID)
		}
		seen[in.ID] = true
		if r.instancePending[in.ID] {
			return plan, fmt.Errorf("instance %q has a write in progress: %w", in.ID, ErrBusy)
		}
		if saved, exists := r.instances[in.ID]; exists {
			plan.Entries = append(plan.Entries, InstanceImportEntry{saved.ID, saved.Name, saved.Type, saved.Enabled, "skip"})
			result.SkippedIDs = append(result.SkippedIDs, in.ID)
			continue
		}
		a, spec, err := r.prepareImportedInstance(in)
		if err != nil {
			return plan, fmt.Errorf("instance %q: %w", in.ID, err)
		}
		plan.Entries = append(plan.Entries, InstanceImportEntry{a.ID, a.Name, a.Type, a.Enabled, "create"})
		apps = append(apps, a)
		result.CreatedIDs = append(result.CreatedIDs, a.ID)
		specs[a.ID] = spec
		if a.Enabled {
			enabled = append(enabled, spec)
		}
	}
	if len(apps) > 0 {
		if len(r.instances)+len(r.instancePending)+len(apps) > 256 {
			return plan, fmt.Errorf("import exceeds saved instance capacity: %w", ErrBusy)
		}
		if err := r.appCapacity("", enabled...); err != nil {
			return plan, fmt.Errorf("import exceeds active app or read dependency capacity: %w", err)
		}
	}
	if preview {
		return plan, nil
	}

	var operation string
	var err error
	if len(apps) == 0 {
		operation, err = r.newOperation("import_app_instances")
		if err == nil {
			r.setInstanceImportResult(operation, result)
			r.finish(operation, "completed", "")
		}
	} else {
		operation, err = r.persist("import_app_instances", func(db *sql.DB) (any, error) {
			return storage.CreateApps(db, apps)
		}, func(write storage.Result) {
			before := r.entityIDs()
			for _, a := range write.Value.([]AppConfig) {
				r.instances[a.ID] = a
				if err := r.installInstance(a, specs[a.ID]); err != nil {
					r.instanceErrors[a.ID] = r.redact(err.Error())
					result.ApplyFailedIDs = append(result.ApplyFailedIDs, a.ID)
				}
			}
			r.refreshAppSubscriptions(before)
			r.setInstanceImportResult(operation, result)
		})
		if err == nil {
			r.trackInstanceWrites(operation, result.CreatedIDs...)
		}
	}
	plan.OperationID = operation
	return plan, err
}

func (r *Runtime) prepareImportedInstance(in InstanceInput) (AppConfig, AppSpec, error) {
	if _, exists := r.registrations[in.ID]; exists {
		return AppConfig{}, AppSpec{}, errors.New("ID belongs to a compiled app instance")
	}
	if strings.TrimSpace(in.Name) == "" || len(in.Name) > 200 {
		return AppConfig{}, AppSpec{}, errors.New("valid display name is required")
	}
	if err := in.normalizeMetadata(); err != nil {
		return AppConfig{}, AppSpec{}, err
	}
	t, ok := r.appTypes[in.Type]
	if !ok {
		return AppConfig{}, AppSpec{}, errors.New("unknown app type")
	}
	a, err := prepareInstance(in, t)
	if err != nil {
		return AppConfig{}, AppSpec{}, err
	}
	spec, err := r.buildInstance(a)
	return a, spec, err
}

func (r *Runtime) setInstanceImportResult(operation string, result instanceImportResult) {
	op := r.operations[operation]
	op.Result, _ = json.Marshal(result)
	r.operations[operation] = op
}
