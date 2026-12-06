package hass

import (
	"appdgo/internal/model"
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/gorilla/websocket"
)

type IntegrationView struct {
	ID     string `json:"entry_id"`
	Domain string `json:"domain"`
	Title  string `json:"title"`
	Status string `json:"state"`
}

type IntegrationsResult struct {
	Entries []IntegrationView `json:"integrations"`
	Page
}

type registryEntity struct {
	ID           string `json:"entity_id"`
	Name         string `json:"name"`
	OriginalName string `json:"original_name"`
	Platform     string `json:"platform"`
	EntryID      string `json:"config_entry_id"`
	DeviceID     string `json:"device_id"`
	DisabledBy   string `json:"disabled_by"`
	HiddenBy     string `json:"hidden_by"`
}

type EntityView struct {
	StateView
	Name        string `json:"name,omitempty"`
	Domain      string `json:"domain"`
	Integration string `json:"integration,omitempty"`
	EntryID     string `json:"config_entry_id,omitempty"`
	DeviceID    string `json:"device_id,omitempty"`
	Registered  bool   `json:"registered"`
	Enabled     bool   `json:"enabled"`
	Hidden      bool   `json:"hidden"`
}

type EntitiesResult struct {
	Entities []EntityView `json:"entities"`
	Page
}

type registryDevice struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	UserName string   `json:"name_by_user"`
	Model    string   `json:"model"`
	EntryIDs []string `json:"config_entries"`
}

type DeviceView struct {
	ID    string `json:"id"`
	Name  string `json:"name,omitempty"`
	Model string `json:"model,omitempty"`
}

type InspectionResult struct {
	EntitiesResult
	Integrations []IntegrationView `json:"integrations"`
	Devices      []DeviceView      `json:"devices"`
	Enabled      int               `json:"enabled"`
	Disabled     int               `json:"disabled"`
	Available    int               `json:"available"`
}

func readInventory(ctx context.Context, settings model.Settings, conn *websocket.Conn, q ReadQuery) (any, error) {
	var integrations []IntegrationView
	if q.Operation != SearchEntities || q.Integration != "" {
		var err error
		integrations, err = readWS[[]IntegrationView](ctx, conn, 1, "config_entries/get")
		if errors.Is(err, errReadCommandUnsupported) {
			integrations, _, err = readHTTP[[]IntegrationView](ctx, settings, "/api/config/config_entries/entry")
		}
		if err != nil {
			return nil, err
		}
		integrations = matchingIntegrations(integrations, q)
	}
	if q.Operation == ListIntegrations {
		start, end := pageBounds(len(integrations), q)
		return IntegrationsResult{Entries: integrations[start:end], Page: page(len(integrations), end)}, nil
	}

	registry, err := readWS[[]registryEntity](ctx, conn, 2, "config/entity_registry/list")
	if err != nil {
		return nil, err
	}
	states, err := readWS[[]readState](ctx, conn, 3, "get_states")
	if err != nil {
		return nil, err
	}
	entities := matchingEntities(registry, states, integrations, q)
	start, end := pageBounds(len(entities), q)
	result := EntitiesResult{Entities: entities[start:end], Page: page(len(entities), end)}
	if q.Operation == SearchEntities {
		return result, nil
	}
	devices, err := readWS[[]registryDevice](ctx, conn, 4, "config/device_registry/list")
	if err != nil {
		return nil, err
	}
	return inspect(result, integrations, entities, devices), nil
}

func matchingIntegrations(entries []IntegrationView, q ReadQuery) []IntegrationView {
	out := make([]IntegrationView, 0, len(entries))
	for _, entry := range entries {
		if q.EntryID != "" && entry.ID != q.EntryID {
			continue
		}
		if q.Integration != "" && entry.Domain != q.Integration {
			continue
		}
		if q.Operation == ListIntegrations && !matchesRead(q.Query, entry.Domain, entry.Title, entry.ID) {
			continue
		}
		out = append(out, entry)
	}
	slices.SortFunc(out, func(a, b IntegrationView) int {
		if diff := cmp.Compare(a.Domain, b.Domain); diff != 0 {
			return diff
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out
}

func matchingEntities(registry []registryEntity, states []readState, integrations []IntegrationView, q ReadQuery) []EntityView {
	byID := make(map[string]readState, len(states))
	for _, state := range states {
		byID[state.ID] = state
	}
	entryDomains := make(map[string]string, len(integrations))
	for _, entry := range integrations {
		entryDomains[entry.ID] = entry.Domain
	}
	entities := make([]EntityView, 0, len(registry))
	for _, row := range registry {
		state, found := byID[row.ID]
		delete(byID, row.ID)
		view := entityView(row, state, found, true)
		if domain := entryDomains[row.EntryID]; domain != "" {
			view.Integration = domain
		}
		if matchesEntity(q, view) {
			entities = append(entities, view)
		}
	}
	for id, state := range byID {
		view := entityView(registryEntity{ID: id}, state, true, false)
		if matchesEntity(q, view) {
			entities = append(entities, view)
		}
	}
	slices.SortFunc(entities, func(a, b EntityView) int { return cmp.Compare(a.ID, b.ID) })
	return entities
}

func entityView(row registryEntity, state readState, found, registered bool) EntityView {
	domain, _, _ := strings.Cut(row.ID, ".")
	view := EntityView{
		StateView: stateView(row.ID, state, found), Domain: domain, Name: row.Name,
		Integration: row.Platform, EntryID: row.EntryID, DeviceID: row.DeviceID,
		Registered: registered, Enabled: row.DisabledBy == "", Hidden: row.HiddenBy != "",
	}
	if view.Name == "" {
		view.Name = state.Attributes.Name
	}
	if view.Name == "" {
		view.Name = row.OriginalName
	}
	if !view.Enabled {
		view.StateView = StateView{ID: row.ID, Availability: "disabled"}
	}
	return view
}

func matchesEntity(q ReadQuery, entity EntityView) bool {
	return (q.Integration == "" || entity.Integration == q.Integration) &&
		(q.EntryID == "" || entity.EntryID == q.EntryID) &&
		(q.DeviceID == "" || entity.DeviceID == q.DeviceID) &&
		(len(q.Domains) == 0 || slices.Contains(q.Domains, entity.Domain)) &&
		(q.Enabled == nil || *q.Enabled == entity.Enabled) &&
		(q.Hidden == nil || *q.Hidden == entity.Hidden) &&
		matchesRead(q.Query, entity.ID, entity.Name)
}

func matchesRead(query string, values ...string) bool {
	text := strings.ToLower(strings.Join(values, " "))
	for _, word := range strings.Fields(strings.ToLower(query)) {
		if !strings.Contains(text, word) {
			return false
		}
	}
	return true
}

func inspect(result EntitiesResult, entries []IntegrationView, entities []EntityView, devices []registryDevice) InspectionResult {
	out := InspectionResult{EntitiesResult: result, Integrations: entries, Devices: []DeviceView{}}
	deviceIDs := make(map[string]bool)
	for _, entity := range entities {
		deviceIDs[entity.DeviceID] = true
		if entity.Enabled {
			out.Enabled++
		} else {
			out.Disabled++
		}
		if entity.Availability == "available" {
			out.Available++
		}
	}
	for _, device := range devices {
		if !deviceIDs[device.ID] && !slices.ContainsFunc(entries, func(entry IntegrationView) bool {
			return slices.Contains(device.EntryIDs, entry.ID)
		}) {
			continue
		}
		name := device.UserName
		if name == "" {
			name = device.Name
		}
		out.Devices = append(out.Devices, DeviceView{ID: device.ID, Name: name, Model: device.Model})
	}
	slices.SortFunc(out.Devices, func(a, b DeviceView) int { return cmp.Compare(a.ID, b.ID) })
	return out
}
