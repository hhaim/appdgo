package main

import (
	"appdgo/internal/hass"
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type hassPage struct {
	Limit  int `json:"limit,omitempty" jsonschema:"Maximum rows on this page. Defaults to 100."`
	Offset int `json:"offset,omitempty" jsonschema:"Start at this offset. Use next_offset from the previous page."`
}

func (page hassPage) values() url.Values {
	values := make(url.Values)
	if page.Limit != 0 {
		values.Set("limit", strconv.Itoa(page.Limit))
	}
	if page.Offset != 0 {
		values.Set("offset", strconv.Itoa(page.Offset))
	}
	return values
}

type integrationInput struct {
	Query       string `json:"query,omitempty" jsonschema:"Search for a configured integration by name or domain."`
	Integration string `json:"integration,omitempty" jsonschema:"Exact integration domain."`
	hassPage
}

type entityInput struct {
	Query       string   `json:"query,omitempty" jsonschema:"Search entity names or IDs."`
	Integration string   `json:"integration,omitempty" jsonschema:"Exact integration domain."`
	EntryID     string   `json:"entry_id,omitempty" jsonschema:"Exact configuration entry ID."`
	DeviceID    string   `json:"device_id,omitempty" jsonschema:"Exact device registry ID."`
	Domains     []string `json:"domains,omitempty" jsonschema:"Filter entity domains such as sensor and binary_sensor."`
	Enabled     *bool    `json:"enabled,omitempty" jsonschema:"Filter by whether the entity is enabled. Omit for all."`
	Hidden      *bool    `json:"hidden,omitempty" jsonschema:"Filter by whether the entity is hidden. Omit for all."`
	hassPage
}

func (in entityInput) values() url.Values {
	values := in.hassPage.values()
	for key, value := range map[string]string{
		"query": in.Query, "integration": in.Integration, "entry_id": in.EntryID, "device_id": in.DeviceID,
	} {
		if value != "" {
			values.Set(key, value)
		}
	}
	for _, domain := range in.Domains {
		values.Add("domain", domain)
	}
	if in.Enabled != nil {
		values.Set("enabled", strconv.FormatBool(*in.Enabled))
	}
	if in.Hidden != nil {
		values.Set("hidden", strconv.FormatBool(*in.Hidden))
	}
	return values
}

type statesInput struct {
	EntityIDs []string `json:"entity_ids" jsonschema:"One to 16 exact Home Assistant entity IDs."`
}

type historyInput struct {
	EntityIDs []string `json:"entity_ids" jsonschema:"One to 16 exact Home Assistant entity IDs."`
	Start     string   `json:"start" jsonschema:"Start timestamp in RFC3339 with a timezone offset."`
	End       string   `json:"end" jsonschema:"End timestamp in RFC3339. The window can be up to 31 days."`
	hassPage
}

func (b *bridge) addHassTools(server *mcp.Server) {
	addHassRead[integrationInput, hass.IntegrationsResult](b, server, hass.ListIntegrations,
		"list_integrations", "List configured Home Assistant integrations and their setup status.", func(in integrationInput) url.Values {
			values := in.hassPage.values()
			values.Set("query", in.Query)
			values.Set("integration", in.Integration)
			return values
		})
	addHassRead[entityInput, hass.EntitiesResult](b, server, hass.SearchEntities,
		"search_entities", "Search Home Assistant entities, including disabled ones, by name, ID, integration, or device.", entityInput.values)
	addHassRead[entityInput, hass.InspectionResult](b, server, hass.InspectIntegration,
		"inspect_integration", "Use an exact Home Assistant integration domain or config entry ID to list its devices, entities and live states.", entityInput.values)
	addHassRead[statesInput, hass.StatesResult](b, server, hass.GetStates,
		"get_states", "Read current Home Assistant states by exact entity IDs.", func(in statesInput) url.Values {
			return url.Values{"entity_id": in.EntityIDs}
		})
	addHassRead[historyInput, hass.HistoryResult](b, server, hass.GetHistory,
		"get_history", "Read recorded Home Assistant state changes for exact entity IDs and a time window.", func(in historyInput) url.Values {
			values := in.hassPage.values()
			values["entity_id"] = in.EntityIDs
			values.Set("start", in.Start)
			values.Set("end", in.End)
			return values
		})
}

func addHassRead[Input, Output any](b *bridge, server *mcp.Server, operation hass.ReadOperation, name, description string, params func(Input) url.Values) {
	mcp.AddTool(server, &mcp.Tool{
		Name: name, Description: description, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in Input) (*mcp.CallToolResult, Output, error) {
		var result Output
		err := b.request(ctx, http.MethodGet, "/api/hass/"+string(operation)+"?"+params(in).Encode(), nil, &result)
		return nil, result, err
	})
}
