// Package tunableplayground provides inert controls for testing configuration UX.
// It never watches entities, schedules work, or sends external commands.
package tunableplayground

import (
	"appdgo"
	"appdgo/ada"
	"appdgo/counters"
	_ "embed"
	"encoding/json"
)

//go:embed config.meta.yaml
var metadata []byte

type Config struct {
	Brightness  int     `json:"brightness"`
	Temperature float64 `json:"temperature"`
	Volume      int     `json:"volume"`
	Active      bool    `json:"active"`
	Quiet       bool    `json:"quiet"`
	Message     string  `json:"message"`
	Prefix      string  `json:"prefix"`
	Repeats     int     `json:"repeats"`
	Delay       float64 `json:"delay"`
	Offset      float64 `json:"offset"`
	Mode        string  `json:"mode"`
	PreviewTime string  `json:"preview_time"`
	Advanced    struct {
		Retries int  `json:"retries"`
		Verbose bool `json:"verbose"`
	} `json:"advanced"`
	DemoEntity string              `json:"demo_entity"`
	Schedule   *ada.ScheduleConfig `json:"weekly_schedule,omitempty"`
}

func Type() appdgo.AppType {
	t, err := appdgo.LoadAppType(metadata, func(id string, raw json.RawMessage) (appdgo.AppSpec, error) {
		var cfg Config
		if err := appdgo.DecodeConfig(raw, &cfg); err != nil {
			return appdgo.AppSpec{}, err
		}
		return New(id, cfg), nil
	})
	if err != nil {
		panic(err)
	}
	return t
}

func New(id string, cfg Config) appdgo.AppSpec {
	var updates uint64
	db := counters.NewCounterDb("playground")
	db.Add(counters.NewRec("live_config_updates_total", "Changed tunable configurations applied to a running instance.", "events", &updates))
	stats := counters.NewCounterDbVec("tunable_playground")
	stats.Add(db)
	return appdgo.AppSpec{
		ID: id, Title: "Tunable playground",
		Counters:   stats,
		Initialize: func(*appdgo.AppContext) error { return nil },
		Recreate:   func() (appdgo.AppSpec, error) { return New(id, cfg), nil },
		PrepareConfig: func(raw json.RawMessage) (func(), error) {
			var next Config
			if err := appdgo.DecodeConfig(raw, &next); err != nil {
				return nil, err
			}
			return func() {
				cfg = next
				updates++
			}, nil
		},
		HTTP: func(_ *appdgo.AppContext, request appdgo.AppRequest) (appdgo.AppResponse, error) {
			if request.Path != "status" {
				return appdgo.AppResponse{}, appdgo.ErrNotFound
			}
			if request.Method != "GET" {
				return appdgo.JSONResponse(405, map[string]string{"error": "use GET"})
			}
			return appdgo.JSONResponse(200, cfg)
		},
	}
}
