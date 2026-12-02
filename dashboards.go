package appdgo

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"slices"

	"appdgo/internal/model"
	"appdgo/internal/storage"
)

type DashboardPlacement = model.DashboardPlacement

type DashboardInfo struct {
	DashboardPlacement
	Name     string   `json:"name"`
	Type     string   `json:"type"`
	TypeName string   `json:"type_name"`
	RoomName string   `json:"room_name,omitempty"`
	Tags     []string `json:"tags,omitempty"`
	Enabled  bool     `json:"enabled"`
	URL      string   `json:"url"`
}

type DashboardLayout struct {
	Revision string          `json:"revision"`
	Entries  []DashboardInfo `json:"entries"`
}

type DashboardLayoutInput struct {
	ExpectedRevision string               `json:"expected_revision"`
	Entries          []DashboardPlacement `json:"entries"`
}

func (r *Runtime) dashboardView() DashboardLayout {
	remaining := make(map[string]DashboardInfo)
	for id, instance := range r.instances {
		typ := r.appTypes[instance.Type]
		if typ.Dashboard == nil {
			continue
		}
		remaining[id] = DashboardInfo{
			DashboardPlacement: DashboardPlacement{ID: id}, Name: instance.Name,
			Type: instance.Type, TypeName: typ.Name, RoomName: instance.RoomName,
			Tags: slices.Clone(instance.Tags), Enabled: instance.Enabled,
			URL: "/dashboards/" + id + "/",
		}
	}
	entries := make([]DashboardInfo, 0, len(remaining))
	for _, placement := range r.dashboardLayout {
		if entry, ok := remaining[placement.ID]; ok {
			entry.DashboardPlacement = placement
			entries = append(entries, entry)
			delete(remaining, placement.ID)
		}
	}
	ids := make([]string, 0, len(remaining))
	for id := range remaining {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		entries = append(entries, remaining[id])
	}
	// Include newly eligible instances so edits made against a stale list conflict.
	hash := sha256.New()
	for _, entry := range entries {
		fmt.Fprintf(hash, "%s:%t\n", entry.ID, entry.Hidden)
	}
	return DashboardLayout{Revision: hex.EncodeToString(hash.Sum(nil)), Entries: entries}
}

func (r *Runtime) Dashboards(ctx context.Context) (DashboardLayout, error) {
	v, err := r.call(ctx, func() (any, error) { return r.dashboardView(), nil })
	if err != nil {
		return DashboardLayout{}, err
	}
	return v.(DashboardLayout), nil
}

func (r *Runtime) SaveDashboardLayout(ctx context.Context, input DashboardLayoutInput) (string, error) {
	if input.Entries == nil || len(input.Entries) > 256 {
		return "", errors.New("provide an ordered list of dashboard placements")
	}
	entries := slices.Clone(input.Entries)
	v, err := r.call(ctx, func() (any, error) {
		if r.dashboardSaving {
			return nil, ErrBusy
		}
		current := r.dashboardView()
		if current.Revision != input.ExpectedRevision {
			return nil, fmt.Errorf("dashboard layout changed; reload it before saving: %w", storage.ErrConflict)
		}
		if len(current.Entries) != len(entries) {
			return nil, errors.New("include each dashboard exactly once")
		}
		ids := make(map[string]bool, len(entries))
		for _, entry := range current.Entries {
			ids[entry.ID] = true
		}
		for _, entry := range entries {
			if !ids[entry.ID] {
				return nil, errors.New("include each dashboard exactly once")
			}
			if r.instancePending[entry.ID] {
				return nil, ErrBusy
			}
			ids[entry.ID] = false
		}
		// Keep preferences for installed instances whose dashboard type is currently unavailable.
		for _, entry := range r.dashboardLayout {
			if _, present := ids[entry.ID]; !present && !r.instancePending[entry.ID] {
				entries = append(entries, entry)
			}
		}
		operation, err := r.persist("save_dashboard_layout", func(db *sql.DB) (any, error) {
			return nil, storage.SaveDashboardLayout(db, entries)
		}, func(storage.Result) { r.dashboardLayout = entries })
		if err != nil {
			return nil, err
		}
		r.dashboardSaving = true
		callback := r.dbCallbacks[operation]
		r.dbCallbacks[operation] = func(result storage.Result) {
			defer func() { r.dashboardSaving = false }()
			callback(result)
		}
		return operation, nil
	})
	if err != nil {
		return "", err
	}
	return v.(string), nil
}

// DashboardAssets returns a registered type's compiled assets for an enabled instance.
func (r *Runtime) DashboardAssets(ctx context.Context, id string) (fs.FS, error) {
	v, err := r.call(ctx, func() (any, error) {
		instance, ok := r.instances[id]
		assets := r.appTypes[instance.Type].Dashboard
		if !ok || !instance.Enabled || assets == nil {
			return nil, ErrNotFound
		}
		return assets, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(fs.FS), nil
}
