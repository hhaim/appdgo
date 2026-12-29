package appdgo

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"time"

	"appdgo/internal/model"
	"appdgo/internal/mqttpublish"
	"appdgo/internal/storage"
)

type MQTTSettingsInput = model.MQTTSettingsInput

type MQTTSettingsView struct {
	model.MQTTSettings
	PasswordConfigured bool               `json:"password_configured"`
	Status             mqttpublish.Status `json:"status"`
}

func (r *Runtime) MQTTSettings(ctx context.Context) (MQTTSettingsView, error) {
	v, err := r.call(ctx, func() (any, error) {
		return r.mqttSettingsView(), nil
	})
	if err != nil {
		return MQTTSettingsView{}, err
	}
	return v.(MQTTSettingsView), nil
}

func (r *Runtime) mqttSettingsView() MQTTSettingsView {
	settings := r.mqttSettings
	configured := settings.Password != ""
	settings.Password, settings.PublisherID = "", ""
	return MQTTSettingsView{MQTTSettings: settings, PasswordConfigured: configured, Status: r.mqttStatus}
}

func newMQTTClientSuffix() string {
	var id [8]byte
	rand.Read(id[:])
	return hex.EncodeToString(id[:])
}

func (r *Runtime) SaveMQTTSettings(ctx context.Context, in MQTTSettingsInput) (string, error) {
	v, err := r.call(ctx, func() (any, error) {
		if in.ExpectedRevision != r.mqttSettings.Revision {
			return nil, storage.ErrConflict
		}
		s, err := in.Candidate(r.mqttSettings)
		if err != nil {
			return nil, err
		}
		if s.PublisherID == "" {
			s.PublisherID = newMQTTClientSuffix()
		}
		return r.persist("save_mqtt_settings", func(db *sql.DB) (any, error) {
			return storage.SaveMQTT(db, s, in.ExpectedRevision)
		}, func(result storage.Result) {
			r.mqttSettings = result.Value.(model.MQTTSettings)
			r.refreshMQTT()
		})
	})
	if err != nil {
		return "", err
	}
	return v.(string), nil
}

func (r *Runtime) TestMQTTConnection(ctx context.Context, in MQTTSettingsInput) (string, error) {
	v, err := r.call(ctx, func() (any, error) {
		if r.mqttProbeRunning {
			return nil, ErrBusy
		}
		in.Enabled = true
		s, err := in.Candidate(r.mqttSettings)
		if err != nil {
			return nil, err
		}
		id, err := r.newOperation("test_mqtt_connection")
		if err != nil {
			return nil, err
		}
		r.mqttProbeRunning = true
		r.progress(id, "testing")
		r.networkWorkers.Add(1)
		go func() {
			defer r.networkWorkers.Done()
			ctx, cancel := context.WithTimeout(r.ctx, 6*time.Second)
			defer cancel()
			err := mqttpublish.Probe(ctx, s, "appdgo-test-"+newMQTTClientSuffix()[:10])
			select {
			case r.probeResults <- probeResult{id: id, err: err, mqtt: true}:
			case <-r.ctx.Done():
			}
		}()
		return id, nil
	})
	if err != nil {
		return "", err
	}
	return v.(string), nil
}

func (r *Runtime) startMQTTWorker(ctx context.Context) {
	w := mqttpublish.Worker{
		Updates: r.mqttUpdates, Status: r.mqttStatuses,
		Command: func(command mqttpublish.Command) {
			select {
			case r.mqttCommands <- command:
			case <-ctx.Done():
			default:
			}
		},
	}
	r.networkWorkers.Add(1)
	go func() {
		defer r.networkWorkers.Done()
		w.Run(ctx)
	}()
}
