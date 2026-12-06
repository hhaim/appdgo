package main

import (
	"appdgo/internal/model"
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func main() {
	base := flag.String("url", "http://127.0.0.1:8080", "AppDGo loopback HTTP(S) URL")
	allow := flag.String("allow-tune", "", "comma-separated AppDGo instance IDs permitted to tune")
	flag.Parse()

	u, err := url.Parse(*base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") ||
		(!strings.EqualFold(u.Hostname(), "localhost") && !net.ParseIP(u.Hostname()).IsLoopback()) ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		log.Fatal("AppDGo URL must be a loopback HTTP(S) origin")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	b := &bridge{
		base: strings.TrimRight(u.String(), "/"), password: os.Getenv("APPDGO_ADMIN_PASSWORD"),
		allowed: strings.Split(*allow, ","),
		http: &http.Client{
			Transport: transport, Timeout: 6 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	if err := b.server().Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		log.Fatal(err)
	}
}

type bridge struct {
	base     string
	password string
	allowed  []string
	http     *http.Client
}

type appMatch struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	Room    string `json:"room,omitempty"`
	Enabled bool   `json:"enabled"`
	CanTune bool   `json:"can_tune"`
}

type listInput struct {
	Query string `json:"query,omitempty" jsonschema:"Filter by name, ID, room, type or tag. Omit to see all supported AC instances."`
}

type listOutput struct {
	Apps []appMatch `json:"apps"`
}

type previewInput struct {
	App       string `json:"app" jsonschema:"AC automation name, room or instance ID"`
	Direction string `json:"direction" jsonschema:"Use warmer for hotter and cooler for colder. Either direction changes the setpoint by 1 degree Celsius."`
	Mode      string `json:"mode,omitempty" jsonschema:"cool or heat. Omit to use the known operating mode."`
	Profile   string `json:"profile,omitempty" jsonschema:"Profile name. Omit to use the current or unambiguous profile."`
}

type applyInput struct {
	AppID     string `json:"app_id" jsonschema:"Exact instance ID returned by preview_tune"`
	Direction string `json:"direction" jsonschema:"Exact direction returned by preview_tune"`
	Mode      string `json:"mode" jsonschema:"Exact mode returned by preview_tune"`
	Profile   string `json:"profile" jsonschema:"Exact profile returned by preview_tune"`
	Revision  int64  `json:"expected_revision" jsonschema:"Exact saved revision returned by preview_tune"`
}

type tunePlan struct {
	AppID     string  `json:"app_id"`
	AppName   string  `json:"app_name"`
	Slider    string  `json:"slider"`
	Direction string  `json:"direction"`
	Mode      string  `json:"mode"`
	Profile   string  `json:"profile"`
	Revision  int64   `json:"expected_revision"`
	Before    float64 `json:"before"`
	After     float64 `json:"after"`
	Unit      string  `json:"unit"`
	Effect    string  `json:"effect"`
	CanTune   bool    `json:"can_tune"`
	Message   string  `json:"message"`
}

type appliedTune struct {
	tunePlan
	saveResult
}

func (b *bridge) server() *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "appdgo", Version: "1.0.0"}, &mcp.ServerOptions{
		Instructions: "Find an AppDGo automation with list_apps and use list_tunables to identify the setting. " +
			"Use preview_tunable to show its current value, proposed value, units and timing. Ask when the app, field or intended value is ambiguous. " +
			"For a request to make an AC automation a bit hotter or colder, preview_tune can resolve the active mode and profile. " +
			"Apply only when the user has asked for the change, using the exact preview fields. Report the result and its timing.",
	})
	b.addHassTools(server)
	b.addTunableTools(server)
	mcp.AddTool(server, &mcp.Tool{
		Name: "list_ac_apps", Description: "Find AppDGo AC automations by name or room.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listInput) (*mcp.CallToolResult, listOutput, error) {
		apps, err := b.apps(ctx)
		if err != nil {
			return nil, listOutput{}, err
		}
		out := listOutput{Apps: []appMatch{}}
		for _, app := range apps {
			if matches(app, in.Query) {
				out.Apps = append(out.Apps, appMatch{
					ID: app.ID, Name: app.Name, Type: app.Type, Room: app.RoomName,
					Enabled: app.Enabled, CanTune: b.canTune(app.ID),
				})
			}
		}
		return nil, out, nil
	})
	mcp.AddTool(server, &mcp.Tool{
		Name: "preview_tune", Description: "Read the AC setpoint slider and preview a 1°C warmer or cooler setting.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in previewInput) (*mcp.CallToolResult, tunePlan, error) {
		app, err := b.findApp(ctx, in.App, false)
		if err != nil {
			return nil, tunePlan{}, err
		}
		change, _, err := b.plan(ctx, app, in.Direction, in.Mode, in.Profile)
		return nil, change, err
	})
	if b.hasTuneAccess() {
		mcp.AddTool(server, &mcp.Tool{
			Name: "apply_tune", Description: "Save exactly the previewed change to an allowed AC automation. Use the revision from preview_tune.",
		}, func(ctx context.Context, _ *mcp.CallToolRequest, in applyInput) (*mcp.CallToolResult, appliedTune, error) {
			out, err := b.apply(ctx, in)
			return nil, out, err
		})
	}
	return server
}

func (b *bridge) hasTuneAccess() bool {
	return slices.ContainsFunc(b.allowed, func(id string) bool { return strings.TrimSpace(id) != "" })
}

func (b *bridge) canTune(id string) bool {
	return slices.ContainsFunc(b.allowed, func(allowed string) bool { return strings.TrimSpace(allowed) == id })
}

func (b *bridge) apps(ctx context.Context) ([]model.AppConfig, error) {
	apps, err := b.savedApps(ctx)
	return slices.DeleteFunc(apps, func(app model.AppConfig) bool {
		return app.Type != "heat-app" && app.Type != "inverter-ac-app"
	}), err
}

func (b *bridge) savedApps(ctx context.Context) ([]model.AppConfig, error) {
	var apps []model.AppConfig
	err := b.request(ctx, http.MethodGet, "/api/app-instances", nil, &apps)
	return apps, err
}

func matches(app model.AppConfig, query string) bool {
	return matchesWords(query, append([]string{app.ID, app.Name, app.RoomName, app.Type, "AC automation"}, app.Tags...)...)
}

func matchesWords(query string, fields ...string) bool {
	haystack := strings.ToLower(strings.Join(fields, " "))
	for _, word := range strings.Fields(strings.ToLower(query)) {
		if !strings.Contains(haystack, word) {
			return false
		}
	}
	return true
}

func (b *bridge) findApp(ctx context.Context, query string, idOnly bool) (model.AppConfig, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return model.AppConfig{}, errors.New("provide the AC automation name, room or instance ID")
	}
	apps, err := b.apps(ctx)
	if err != nil {
		return model.AppConfig{}, err
	}
	for _, app := range apps {
		if app.ID == query || (!idOnly && strings.EqualFold(app.ID, query)) {
			return app, nil
		}
	}
	if !idOnly {
		exact := []model.AppConfig{}
		partial := []model.AppConfig{}
		for _, app := range apps {
			if strings.EqualFold(app.Name, query) {
				exact = append(exact, app)
			} else if matches(app, query) {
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
			return model.AppConfig{}, fmt.Errorf("multiple AC automations match %q. Ask which one: %s", query, strings.Join(names, ", "))
		}
	}
	return model.AppConfig{}, fmt.Errorf("no AC automation matches %q. Use list_ac_apps to find the instance", query)
}
