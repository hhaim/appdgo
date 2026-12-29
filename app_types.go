package appdgo

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"appdgo/internal/model"
	"appdgo/internal/storage"
)

// AppType is compiled into the host. New only validates/configures a fresh
// object; I/O and runtime registrations belong in AppSpec.Initialize.
type AppType struct {
	ID                string                                         `json:"id" yaml:"id"`
	Name              string                                         `json:"name" yaml:"label"`
	Description       string                                         `json:"description" yaml:"description"`
	Tags              []string                                       `json:"tags,omitempty" yaml:"tags"`
	ConfigDescription string                                         `json:"config_description" yaml:"config_description"`
	SchemaVersion     int                                            `json:"schema_version" yaml:"schema_version"`
	Types             map[string]ConfigType                          `json:"types,omitempty" yaml:"types"`
	Fields            ConfigFields                                   `json:"fields" yaml:"fields"`
	New               func(string, json.RawMessage) (AppSpec, error) `json:"-" yaml:"-"`
	Dashboard         fs.FS                                          `json:"-" yaml:"-"` // Optional immutable assets rooted at index.html.
}

type AppConfig = model.AppConfig
type SliderRange = model.SliderRange

type instanceConflict struct{ message string }

func (e instanceConflict) Error() string { return e.message }
func (e instanceConflict) Unwrap() error { return storage.ErrConflict }

type InstanceInput struct {
	ID               string                 `json:"id"`
	Type             string                 `json:"type"`
	Name             string                 `json:"name"`
	RoomName         string                 `json:"room_name"`
	Tags             []string               `json:"tags"`
	SliderRanges     map[string]SliderRange `json:"slider_ranges,omitempty"`
	Enabled          bool                   `json:"enabled"`
	ExpectedRevision int64                  `json:"expected_revision"`
	SchemaVersion    int                    `json:"schema_version,omitempty"`
	Config           json.RawMessage        `json:"config"`
}

// DecodeConfig rejects extra fields instead of silently dropping JSON edits.
func DecodeConfig(raw json.RawMessage, out any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("configuration must contain one JSON object")
	}
	return nil
}

func (r *Runtime) buildInstance(a AppConfig) (spec AppSpec, err error) {
	defer func() {
		if recover() != nil {
			spec = AppSpec{}
			err = errors.New("app factory panicked")
		}
	}()
	t, ok := r.appTypes[a.Type]
	if !ok {
		return spec, errors.New("app type is not registered in this host")
	}
	if a.SchemaVersion != t.SchemaVersion {
		return spec, errors.New("configuration schema version is unsupported; an explicit migration is required")
	}
	config, err := t.normalize(a.Config)
	if err != nil {
		return spec, err
	}
	spec, err = t.New(a.ID, config)
	if err != nil {
		return spec, err
	}
	if err := validateCounters(spec.Counters); err != nil {
		return spec, err
	}
	if spec.ID != a.ID || spec.Initialize == nil {
		return spec, errors.New("factory returned an invalid app specification")
	}
	if len(spec.ReadDependencies) > 256 {
		return spec, ErrBusy
	}
	for _, id := range spec.ReadDependencies {
		if !model.ValidEntity(id) {
			return spec, errors.New("invalid read dependency")
		}
	}
	if err := preparePublished(&spec); err != nil {
		return spec, err
	}
	spec.Title = a.Name
	return spec, nil
}

func (r *Runtime) RegisterType(ctx context.Context, t AppType) error {
	if !appID.MatchString(t.ID) || strings.TrimSpace(t.Name) == "" || strings.TrimSpace(t.Description) == "" || strings.TrimSpace(t.ConfigDescription) == "" || t.New == nil || len(t.Fields) > 64 {
		return errors.New("app type ID, name, fields and factory are required")
	}
	if t.SchemaVersion == 0 {
		t.SchemaVersion = 1
	}
	if err := t.validateSchema(); err != nil {
		return err
	}
	// Copy metadata and defaults: no caller-owned slices/maps escape into G1.
	factory := t.New
	dashboard := t.Dashboard
	normalizers := map[string]func(json.RawMessage) (json.RawMessage, error){}
	for id, typ := range t.Types {
		normalizers[id] = typ.Normalize
	}
	b, err := json.Marshal(t)
	if err != nil {
		return err
	}
	if len(b) > maxSDKPayload {
		return ErrBusy
	}
	// Decode into fresh storage. Unmarshaling over t would reuse caller-owned
	// field slices and maps, allowing later mutations to change the catalogue.
	t = AppType{}
	if err = json.Unmarshal(b, &t); err != nil {
		return err
	}
	t.New = factory
	t.Dashboard = dashboard
	for id, fn := range normalizers {
		typ := t.Types[id]
		typ.Normalize = fn
		t.Types[id] = typ
	}
	_, err = r.call(ctx, func() (any, error) {
		if _, ok := r.appTypes[t.ID]; ok {
			return nil, errors.New("app type already registered")
		}
		if len(r.appTypes) >= 64 {
			return nil, ErrBusy
		}
		r.appTypes[t.ID] = t
		ids := []string{}
		for id, a := range r.instances {
			if a.Type == t.ID {
				ids = append(ids, id)
			}
		}
		sort.Strings(ids)
		before := r.entityIDs()
		for _, id := range ids {
			a := r.instances[id]
			if a.Enabled {
				spec, err := r.buildInstance(a)
				if err == nil {
					err = r.installInstance(a, spec)
				}
				if err != nil {
					r.instanceErrors[id] = r.redact(err.Error())
				}
			}
		}
		r.refreshAppSubscriptions(before)
		return nil, nil
	})
	return err
}

func (r *Runtime) AppTypes(ctx context.Context) (json.RawMessage, error) {
	v, err := r.call(ctx, func() (any, error) {
		types := []AppType{}
		for _, t := range r.appTypes {
			types = append(types, t)
		}
		sort.Slice(types, func(i, j int) bool { return types[i].ID < types[j].ID })
		return json.Marshal(types)
	})
	if err != nil {
		return nil, err
	}
	return v.([]byte), nil
}

func (r *Runtime) AppInstances(ctx context.Context) (json.RawMessage, error) {
	v, err := r.call(ctx, func() (any, error) {
		apps := []AppConfig{}
		for _, a := range r.instances {
			apps = append(apps, a)
		}
		sort.Slice(apps, func(i, j int) bool { return apps[i].ID < apps[j].ID })
		return json.Marshal(apps)
	})
	if err != nil {
		return nil, err
	}
	return v.([]byte), nil
}

// SavedInstance returns a copy of the persisted configuration for one instance.
func (r *Runtime) SavedInstance(ctx context.Context, id string) (AppConfig, error) {
	v, err := r.call(ctx, func() (any, error) {
		a, ok := r.instances[id]
		if !ok {
			return nil, ErrNotFound
		}
		a.Config = slices.Clone(a.Config)
		a.Tags = slices.Clone(a.Tags)
		a.SliderRanges = maps.Clone(a.SliderRanges)
		return a, nil
	})
	if err != nil {
		return AppConfig{}, err
	}
	return v.(AppConfig), nil
}

func (r *Runtime) instanceCapacity(a AppConfig, spec AppSpec) error {
	if a.Enabled {
		return r.appCapacity(a.ID, spec)
	}
	return r.appCapacity(a.ID)
}

func (r *Runtime) appCapacity(replaceID string, additions ...AppSpec) error {
	count := len(r.apps)
	if _, ok := r.apps[replaceID]; ok {
		count--
	}
	if count+len(additions) > 256 {
		return ErrBusy
	}
	set := map[string]bool{}
	for id := range r.entities {
		set[id] = true
	}
	for id, app := range r.apps {
		if id != replaceID {
			for _, entity := range app.spec.ReadDependencies {
				set[entity] = true
			}
		}
	}
	for _, spec := range additions {
		for _, id := range spec.ReadDependencies {
			set[id] = true
		}
	}
	if len(set) > 512 {
		return ErrBusy
	}
	return r.publishedCapacity(replaceID, additions...)
}

func (r *Runtime) installInstance(a AppConfig, spec AppSpec) error {
	if err := r.instanceCapacity(a, spec); err != nil {
		return err
	}
	r.removeOwned(a.ID)
	delete(r.apps, a.ID)
	delete(r.registrations, a.ID)
	delete(r.instanceErrors, a.ID)
	if a.Enabled {
		manifest := a
		manifest.Config = append(json.RawMessage(nil), a.Config...)
		r.registrations[a.ID] = appRegistration{factory: func() (AppSpec, error) { return r.buildInstance(manifest) }, config: manifest, id: a.ID, title: a.Name, dependencies: append([]string(nil), spec.ReadDependencies...)}
		r.appGeneration++
		r.apps[a.ID] = r.newAppInstance(spec, r.appGeneration)
		r.apps[a.ID].appliedConfig = append(json.RawMessage(nil), a.Config...)
		r.apps[a.ID].appliedRevision = a.Revision
		if len(spec.published) != 0 {
			r.scheduleMQTTBatch()
		}
	}
	r.refreshTrackedEntities()
	return nil
}

func (r *Runtime) refreshAppSubscriptions(before []string) {
	if r.settings.Revision > 0 && !slices.Equal(before, r.entityIDs()) {
		r.restart()
	} else {
		r.initializeApps()
	}
}

var instanceIDSeparator = regexp.MustCompile(`[^a-z0-9]+`)

// nextInstanceID runs on the runtime owner, alongside create admission.
func (r *Runtime) nextInstanceID(name string) string {
	base := strings.Trim(instanceIDSeparator.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if base == "" {
		base = "app"
	} else if base[0] < 'a' {
		base = "app-" + base
	}
	for n := 1; ; n++ {
		suffix := ""
		if n > 1 {
			suffix = "-" + strconv.Itoa(n)
		}
		id := strings.TrimRight(base[:min(len(base), 64-len(suffix))], "-") + suffix
		_, saved := r.instances[id]
		_, registered := r.registrations[id]
		if id != "system" && id != "ui" && !saved && !registered && !r.instancePending[id] {
			return id
		}
	}
}

func (in InstanceInput) copy() InstanceInput {
	in.Config = slices.Clone(in.Config)
	in.Tags = slices.Clone(in.Tags)
	in.SliderRanges = maps.Clone(in.SliderRanges)
	return in
}

func (in *InstanceInput) normalizeMetadata() error {
	in.RoomName = strings.TrimSpace(in.RoomName)
	if len(in.RoomName) > 200 || len(in.Tags) > 32 {
		return errors.New("room name must be at most 200 bytes and tags must contain at most 32 values")
	}
	tags := make([]string, 0, len(in.Tags))
	seenTags := map[string]bool{}
	for _, tag := range in.Tags {
		tag = strings.TrimSpace(tag)
		if len(tag) > 64 {
			return errors.New("each tag must be at most 64 bytes")
		}
		key := strings.ToLower(tag)
		if tag != "" && !seenTags[key] {
			tags = append(tags, tag)
			seenTags[key] = true
		}
	}
	in.Tags = tags
	return nil
}

func validInstanceID(id string) bool {
	return appID.MatchString(id) && id != "system" && id != "ui"
}

func prepareInstance(in InstanceInput, t AppType) (AppConfig, error) {
	if in.SchemaVersion != 0 && in.SchemaVersion != t.SchemaVersion {
		return AppConfig{}, errors.New("configuration schema version mismatch")
	}
	config, err := t.normalize(in.Config)
	if err != nil {
		return AppConfig{}, err
	}
	if err := t.validateSliderRanges(in.SliderRanges); err != nil {
		return AppConfig{}, err
	}
	return AppConfig{ID: in.ID, Type: in.Type, Name: strings.TrimSpace(in.Name), RoomName: in.RoomName, Tags: in.Tags, SliderRanges: in.SliderRanges, Enabled: in.Enabled, Config: config, SchemaVersion: t.SchemaVersion}, nil
}

// SaveInstance saves a complete configuration. A create with an empty ID
// receives a unique ID derived from its display name.
func (r *Runtime) SaveInstance(ctx context.Context, in InstanceInput, create bool) (string, error) {
	in = in.copy()
	if err := in.normalizeMetadata(); err != nil {
		return "", err
	}
	v, err := r.call(ctx, func() (any, error) {
		if strings.TrimSpace(in.Name) == "" || len(in.Name) > 200 {
			return nil, errors.New("valid instance ID and display name are required")
		}
		if create && in.ID == "" {
			in.ID = r.nextInstanceID(in.Name)
		}
		if r.instancePending[in.ID] {
			return nil, ErrBusy
		}
		if !validInstanceID(in.ID) {
			return nil, errors.New("valid instance ID and display name are required")
		}
		old, exists := r.instances[in.ID]
		if create && exists {
			return nil, instanceConflict{message: "Instance ID \"" + in.ID + "\" already exists. Choose a different ID or edit the existing instance."}
		}
		if !create && !exists {
			return nil, ErrNotFound
		}
		if old.Revision != in.ExpectedRevision {
			return nil, instanceConflict{message: "This instance changed since you opened it. Reload the saved instance before saving your changes."}
		}
		if _, ephemeral := r.apps[in.ID]; ephemeral && !exists {
			return nil, errors.New("ID belongs to a compiled app instance")
		}
		if create && len(r.instances)+len(r.instancePending) >= 256 {
			return nil, ErrBusy
		}
		t, ok := r.appTypes[in.Type]
		if !ok {
			return nil, errors.New("unknown app type")
		}
		if exists && old.Type != in.Type {
			return nil, errors.New("an instance's app type cannot be changed")
		}
		a, err := prepareInstance(in, t)
		if err != nil {
			return nil, err
		}
		config := a.Config
		// Construct/validate before committing, without touching a running object.
		spec, err := r.buildInstance(a)
		if err != nil {
			return nil, err
		}
		if err = r.instanceCapacity(a, spec); err != nil {
			return nil, err
		}
		active := r.apps[a.ID]
		replace := !exists || old.Enabled != a.Enabled || (a.Enabled && active == nil)
		live := false
		if !replace && active != nil && a.Enabled && t.canApplyLive(active.appliedConfig, config) {
			live = sameConfig(active.appliedConfig, config) || active.spec.PrepareConfig != nil
			if live && !sameConfig(active.appliedConfig, config) {
				if _, err := prepareConfig(active.spec.PrepareConfig, config); err != nil {
					return nil, err
				}
			}
		}
		active = nil // Never capture an old app in the durable completion.
		var operation string
		operation, err = r.persist("save_app_instance", func(db *sql.DB) (any, error) { return storage.SaveApp(db, a, in.ExpectedRevision, create) }, func(result storage.Result) {
			committed := result.Value.(AppConfig)
			r.instances[a.ID] = committed
			if replace {
				before := r.entityIDs()
				if err := r.installInstance(committed, spec); err != nil {
					r.instanceErrors[a.ID] = r.redact(err.Error())
					r.finish(operation, "failed", "configuration saved, but app could not be applied: "+err.Error())
					return
				}
				r.refreshAppSubscriptions(before)
			} else if live {
				current := r.apps[a.ID]
				if current == nil || !t.canApplyLive(current.appliedConfig, config) {
					r.instanceOperationResult(operation, a.ID)
					return
				}
				apply := func() {}
				var err error
				if !sameConfig(current.appliedConfig, config) {
					if current.spec.PrepareConfig == nil {
						r.instanceOperationResult(operation, a.ID)
						return
					}
					apply, err = prepareConfig(current.spec.PrepareConfig, config)
				}
				if err == nil {
					err = installConfig(apply)
				}
				if err != nil {
					// A broken app hook must not take down the owner. Its state
					// is uncertain; stop only this instance and require restart.
					before := r.entityIDs()
					r.removeOwned(a.ID)
					delete(r.apps, a.ID)
					r.refreshTrackedEntities()
					r.refreshAppSubscriptions(before)
					r.instanceErrors[a.ID] = err.Error()
					r.finish(operation, "failed", "configuration saved, but live application failed; restart this app")
					return
				}
				current.appliedConfig = append(json.RawMessage(nil), config...)
				current.appliedRevision = committed.Revision
				current.spec.Title = committed.Name
				manifest := committed
				manifest.Config = append(json.RawMessage(nil), config...)
				registration := r.registrations[a.ID]
				registration.config = manifest
				registration.factory = func() (AppSpec, error) { return r.buildInstance(manifest) }
				r.registrations[a.ID] = registration
			}
			r.instanceOperationResult(operation, a.ID)
		})
		if err == nil {
			r.trackInstanceWrites(operation, in.ID)
		}
		return operation, err
	})
	if err != nil {
		return "", err
	}
	return v.(string), nil
}

func (r *Runtime) DeleteInstance(ctx context.Context, id string, expected int64) (string, error) {
	v, err := r.call(ctx, func() (any, error) {
		if r.instancePending[id] {
			return nil, ErrBusy
		}
		a, ok := r.instances[id]
		if !ok {
			return nil, ErrNotFound
		}
		if a.Revision != expected {
			return nil, storage.ErrConflict
		}
		operation, err := r.persist("delete_app_instance", func(db *sql.DB) (any, error) { return nil, storage.DeleteApp(db, id, expected) }, func(storage.Result) {
			before := r.entityIDs()
			r.removeOwned(id)
			delete(r.apps, id)
			delete(r.instances, id)
			delete(r.dashboardHistory, id)
			delete(r.historyDirty, id)
			r.dashboardLayout = slices.DeleteFunc(r.dashboardLayout, func(entry model.DashboardPlacement) bool { return entry.ID == id })
			delete(r.registrations, id)
			delete(r.instanceErrors, id)
			r.refreshTrackedEntities()
			r.refreshAppSubscriptions(before)
		})
		if err == nil {
			r.trackInstanceWrites(operation, id)
		}
		return operation, err
	})
	if err != nil {
		return "", err
	}
	return v.(string), nil
}

func (r *Runtime) trackInstanceWrites(operation string, ids ...string) {
	for _, id := range ids {
		r.instancePending[id] = true
	}
	callback := r.dbCallbacks[operation]
	r.dbCallbacks[operation] = func(result storage.Result) {
		defer func() {
			for _, id := range ids {
				delete(r.instancePending, id)
			}
		}()
		callback(result)
	}
}
