package main

import (
	"appdgo"
	"appdgo/internal/model"
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type appSearch struct {
	Query string `json:"query,omitempty" jsonschema:"Search words across name, ID, room, app type and tags"`
	Tag   string `json:"tag,omitempty" jsonschema:"Exact instance or app type tag, case insensitive"`
}

type discoveredApp struct {
	appMatch
	Tags []string `json:"tags"`
}

type catalogueEntry struct {
	model.AppConfig
	typ  appdgo.AppType
	tags []string
}

func (b *bridge) catalogue(ctx context.Context) ([]catalogueEntry, error) {
	apps, err := b.savedApps(ctx)
	if err != nil {
		return nil, err
	}
	var types []appdgo.AppType
	if err := b.request(ctx, http.MethodGet, "/api/app-types", nil, &types); err != nil {
		return nil, err
	}
	byID := make(map[string]appdgo.AppType, len(types))
	for _, typ := range types {
		byID[typ.ID] = typ
	}
	entries := make([]catalogueEntry, 0, len(apps))
	for _, app := range apps {
		typ := byID[app.Type]
		tags := []string{}
		for _, tag := range append(slices.Clone(app.Tags), typ.Tags...) {
			if !hasTag(tags, tag) {
				tags = append(tags, tag)
			}
		}
		entries = append(entries, catalogueEntry{AppConfig: app, typ: typ, tags: tags})
	}
	return entries, nil
}

func hasTag(tags []string, tag string) bool {
	return slices.ContainsFunc(tags, func(candidate string) bool { return strings.EqualFold(candidate, tag) })
}

func (a catalogueEntry) matches(query string) bool {
	return matchesWords(query, append([]string{a.ID, a.Name, a.RoomName, a.Type, a.typ.Name}, a.tags...)...)
}

func (b *bridge) findConfiguredApp(ctx context.Context, query string, idOnly bool) (catalogueEntry, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return catalogueEntry{}, errors.New("provide an app ID, name, room or tag")
	}
	apps, err := b.catalogue(ctx)
	if err != nil {
		return catalogueEntry{}, err
	}
	for _, app := range apps {
		if app.ID == query {
			return app, nil
		}
	}
	if !idOnly {
		exact, partial := []catalogueEntry{}, []catalogueEntry{}
		for _, app := range apps {
			if strings.EqualFold(app.Name, query) || strings.EqualFold(app.ID, query) {
				exact = append(exact, app)
			} else if app.matches(query) {
				partial = append(partial, app)
			}
		}
		if len(exact) > 0 {
			partial = exact
		}
		if len(partial) == 1 {
			return partial[0], nil
		}
		if len(partial) > 1 {
			names := make([]string, 0, len(partial))
			for _, app := range partial {
				names = append(names, fmt.Sprintf("%s (%s)", app.Name, app.ID))
			}
			return catalogueEntry{}, fmt.Errorf("multiple apps match %q. Ask which one: %s", query, strings.Join(names, ", "))
		}
	}
	return catalogueEntry{}, fmt.Errorf("no app matches %q. Use list_apps to find the instance", query)
}

type tunableSearch struct {
	App   string `json:"app" jsonschema:"Instance ID, name, room or tag"`
	Query string `json:"query,omitempty" jsonschema:"Search for labels, paths, units or descriptions. Omit to see all tunables."`
}

type tunableList struct {
	AppID    string    `json:"app_id"`
	AppName  string    `json:"app_name"`
	Revision int64     `json:"saved_revision"`
	CanTune  bool      `json:"can_tune"`
	Tunables []tunable `json:"tunables"`
}

type appSearchResult struct {
	Apps []discoveredApp `json:"apps"`
}

func (b *bridge) addTunableTools(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name: "list_apps", Description: "Find AppDGo instances by name, room, ID, type or tag.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in appSearch) (*mcp.CallToolResult, appSearchResult, error) {
		catalogue, err := b.catalogue(ctx)
		if err != nil {
			return nil, appSearchResult{}, err
		}
		out := appSearchResult{Apps: []discoveredApp{}}
		tag := strings.TrimSpace(in.Tag)
		for _, app := range catalogue {
			if app.matches(in.Query) && (tag == "" || hasTag(app.tags, tag)) {
				out.Apps = append(out.Apps, discoveredApp{
					appMatch: appMatch{ID: app.ID, Name: app.Name, Room: app.RoomName, Type: app.Type,
						Enabled: app.Enabled, CanTune: b.canTune(app.ID)},
					Tags: app.tags,
				})
			}
		}
		return nil, out, nil
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "list_tunables", Description: "Read an app's tunables with current values, paths, labels, help, units, options and apply behavior.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in tunableSearch) (*mcp.CallToolResult, tunableList, error) {
		app, err := b.findConfiguredApp(ctx, in.App, false)
		if err != nil {
			return nil, tunableList{}, err
		}
		_, refs, err := app.tunables()
		if err != nil {
			return nil, tunableList{}, err
		}
		out := tunableList{AppID: app.ID, AppName: app.Name, Revision: app.Revision, CanTune: b.canTune(app.ID), Tunables: []tunable{}}
		for _, ref := range refs {
			if ref.matches(in.Query) {
				out.Tunables = append(out.Tunables, ref.tunable)
			}
		}
		return nil, out, nil
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "preview_tunable", Description: "Preview changing one AppDGo tunable to an exact value. Use list_tunables to resolve the field and units first.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in previewTunableInput) (*mcp.CallToolResult, tunablePlan, error) {
		app, err := b.findConfiguredApp(ctx, in.App, false)
		if err != nil {
			return nil, tunablePlan{}, err
		}
		preview, _, err := b.planTunable(app, in.Field, in.Value, false)
		return nil, preview, err
	})
	if b.hasTuneAccess() {
		mcp.AddTool(server, &mcp.Tool{
			Name: "apply_tunable", Description: "Save one tunable on an allowed instance using the exact path, value and revision from preview_tunable.",
		}, func(ctx context.Context, _ *mcp.CallToolRequest, in applyTunableInput) (*mcp.CallToolResult, savedTunable, error) {
			out, err := b.applyTunable(ctx, in)
			return nil, out, err
		})
	}
}
