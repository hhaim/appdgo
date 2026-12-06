package generalmonitornotification

import (
	"appdgo"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	typeID         = "general-monitor-notification"
	maxEvaluations = 32
)

//go:embed config.meta.yaml
var metadata []byte

//go:embed dashboard/*
var assets embed.FS

var (
	ruleID   = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	routeID  = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,19}$`)
	sensorID = regexp.MustCompile(`^(binary_sensor|sensor)\.[a-z0-9_]+$`)
	notifyID = regexp.MustCompile(`^notify\.[a-z0-9_]+$`)
)

type routeConfig struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	Connection string `json:"connection"`
	Service    string `json:"service"`
	Target     string `json:"target,omitempty"`
}

type ruleConfig struct {
	ID             string          `json:"id"`
	Label          string          `json:"label"`
	Category       string          `json:"category"`
	Sensors        []string        `json:"sensors"`
	Operator       string          `json:"operator"`
	Threshold      json.RawMessage `json:"threshold"`
	Unit           string          `json:"unit"`
	ForSeconds     int             `json:"for_seconds"`
	SampleSeconds  *int            `json:"sample_every_seconds"`
	Priority       string          `json:"priority"`
	Routes         []string        `json:"routes"`
	NotifyRecovery bool            `json:"notify_recovery"`
	Message        string          `json:"message"`
	Recovery       string          `json:"recovery_message"`
}

type config struct {
	Routes []routeConfig `json:"notification_routes"`
	Rules  []ruleConfig  `json:"rules"`
}

type rule struct {
	ruleConfig
	thresholdText   string
	thresholdNumber *float64
	hold            time.Duration
}

func Type() appdgo.AppType {
	typ, err := appdgo.LoadAppType(metadata, newApp)
	if err != nil {
		panic(err)
	}
	typ.Dashboard, err = fs.Sub(assets, "dashboard")
	if err != nil {
		panic(err)
	}
	return typ
}

func newApp(id string, raw json.RawMessage) (appdgo.AppSpec, error) {
	var cfg config
	if err := appdgo.DecodeConfig(raw, &cfg); err != nil {
		return appdgo.AppSpec{}, err
	}
	a := &monitor{byEntity: make(map[string][]*evaluation), days: make(map[string]int)}
	deps, err := a.configure(cfg)
	if err != nil {
		return appdgo.AppSpec{}, err
	}
	// The checkpoint depends on the routes and predicates, including their order.
	// Presentation edits preserve the recorded wording of existing incidents.
	for i := range cfg.Rules {
		cfg.Rules[i].Label, cfg.Rules[i].Message, cfg.Rules[i].Recovery = "", "", ""
	}
	canonical, err := json.Marshal(cfg)
	if err != nil {
		return appdgo.AppSpec{}, err
	}
	return appdgo.AppSpec{
		ID: id, Title: "General Monitor Notification", ReadDependencies: deps, AllowUnavailableInputs: true,
		Initialize: a.initialize, HTTP: a.handleHTTP,
		DashboardHistory: &appdgo.DashboardHistory{
			Version: 1, Source: fmt.Sprintf("%x", sha256.Sum256(canonical)), Snapshot: a.checkpoint, Restore: a.restore,
		},
	}, nil
}

func (a *monitor) configure(cfg config) ([]string, error) {
	if len(cfg.Rules) == 0 || len(cfg.Routes) > 8 {
		return nil, fmt.Errorf("provide at least one rule and at most eight route definitions")
	}
	routes := make(map[string]routeConfig, len(cfg.Routes))
	for _, route := range cfg.Routes {
		if _, exists := routes[route.ID]; exists || !routeID.MatchString(route.ID) {
			return nil, fmt.Errorf("invalid or duplicate route ID %q", route.ID)
		}
		switch route.Type {
		case "pagefire":
			if route.Connection == "" {
				route.Connection = "default"
			}
			if route.Connection != "default" || route.Service != "" || route.Target != "" {
				return nil, fmt.Errorf("route %s must use the default PageFire connection", route.ID)
			}
		case "telegram":
			if route.Connection != "" || len(route.Service) > 128 || !notifyID.MatchString(route.Service) {
				return nil, fmt.Errorf("route %s requires a Home Assistant notify service", route.ID)
			}
			if route.Service == "notify.send_message" {
				if len(route.Target) > 128 || !notifyID.MatchString(route.Target) {
					return nil, fmt.Errorf("route %s requires a notify entity target for notify.send_message", route.ID)
				}
			} else if route.Target != "" {
				return nil, fmt.Errorf("route %s may only set a target with notify.send_message", route.ID)
			}
		default:
			return nil, fmt.Errorf("route %s has unknown destination %q", route.ID, route.Type)
		}
		routes[route.ID] = route
	}

	var deps []string
	ruleIDs := make(map[string]bool)
	samplers := make(map[int]*sampler)
	for _, spec := range cfg.Rules {
		if ruleIDs[spec.ID] || !ruleID.MatchString(spec.ID) {
			return nil, fmt.Errorf("invalid or duplicate rule ID %q", spec.ID)
		}
		ruleIDs[spec.ID] = true
		if len(spec.Routes) > 4 {
			return nil, fmt.Errorf("rule %s may use at most four routes", spec.ID)
		}
		compiled, err := compileRule(spec)
		if err != nil {
			return nil, fmt.Errorf("rule %s: %w", spec.ID, err)
		}
		if len(a.evaluations)+len(spec.Sensors) > maxEvaluations || len(spec.Sensors) == 0 {
			return nil, fmt.Errorf("provide at least one sensor per rule and at most %d rule/sensor pairs per instance", maxEvaluations)
		}
		var bindings []routeConfig
		destinations := make(map[string]bool)
		for _, id := range spec.Routes {
			route, ok := routes[id]
			if !ok {
				return nil, fmt.Errorf("rule %s references unknown route %q", spec.ID, id)
			}
			key := route.Type + "/" + route.Connection + "/" + route.Service + "/" + route.Target
			if destinations[key] {
				return nil, fmt.Errorf("rule %s repeats destination %q", spec.ID, id)
			}
			destinations[key] = true
			bindings = append(bindings, route)
		}
		entities := make(map[string]bool)
		for _, id := range spec.Sensors {
			if len(id) > 128 || !sensorID.MatchString(id) || entities[id] {
				return nil, fmt.Errorf("rule %s has invalid or duplicate sensor %q", spec.ID, id)
			}
			entities[id] = true
			e := &evaluation{rule: compiled, entity: id}
			for _, route := range bindings {
				e.routes = append(e.routes, &binding{route: route, reconcile: route.Type == "pagefire" && compiled.Priority == "high"})
			}
			if spec.SampleSeconds != nil {
				interval := *spec.SampleSeconds
				if samplers[interval] == nil {
					samplers[interval] = &sampler{interval: time.Duration(interval) * time.Second}
					a.samplers = append(a.samplers, samplers[interval])
				}
				e.sampler = samplers[interval]
				e.sampler.evaluations = append(e.sampler.evaluations, e)
			}
			if len(a.byEntity[id]) == 0 {
				deps = append(deps, id)
			}
			a.byEntity[id] = append(a.byEntity[id], e)
			a.evaluations = append(a.evaluations, e)
		}
	}
	return deps, nil
}

func compileRule(spec ruleConfig) (*rule, error) {
	spec.Label = strings.TrimSpace(spec.Label)
	if spec.Label == "" || len(spec.Label) > 80 || len(spec.Unit) > 24 {
		return nil, fmt.Errorf("provide a label of at most 80 bytes and a unit of at most 24 bytes")
	}
	switch spec.Operator {
	case "eq", "gt", "lt":
	default:
		return nil, fmt.Errorf("unknown comparison %q", spec.Operator)
	}
	switch spec.Category {
	case "water", "fire", "air_quality":
	default:
		return nil, fmt.Errorf("unknown category %q", spec.Category)
	}
	if spec.ForSeconds < 0 || spec.ForSeconds > 86400 || spec.SampleSeconds != nil && (*spec.SampleSeconds <= 0 || *spec.SampleSeconds > 86400 || spec.ForSeconds > 0 && spec.ForSeconds < *spec.SampleSeconds) {
		return nil, fmt.Errorf("invalid hold or sampling interval")
	}
	if spec.Priority == "" {
		spec.Priority = "high"
	}
	switch spec.Priority {
	case "high", "mid", "low":
	default:
		return nil, fmt.Errorf("unknown priority %q", spec.Priority)
	}
	if spec.Recovery == "" {
		spec.Recovery = "{sensor} returned within the limit."
	}
	for _, text := range []string{spec.Message, spec.Recovery} {
		if err := validateTemplate(text); err != nil {
			return nil, err
		}
	}
	r := &rule{ruleConfig: spec, hold: time.Duration(spec.ForSeconds) * time.Second}
	var threshold any
	if err := json.Unmarshal(spec.Threshold, &threshold); err != nil {
		return nil, fmt.Errorf("invalid comparison threshold: %w", err)
	}
	switch value := threshold.(type) {
	case string:
		if spec.Operator != "eq" || strings.TrimSpace(value) == "" || value == "unknown" || value == "unavailable" || len(value) > 80 {
			return nil, fmt.Errorf("string thresholds require eq and a usable state of at most 80 bytes")
		}
		r.thresholdText = value
	case float64:
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return nil, fmt.Errorf("threshold must be finite")
		}
		r.thresholdNumber = &value
		r.thresholdText = strconv.FormatFloat(value, 'g', -1, 64)
	default:
		return nil, fmt.Errorf("threshold must be a string or number")
	}
	return r, nil
}
