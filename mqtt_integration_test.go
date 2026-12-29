package appdgo_test

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"appdgo"
	"appdgo/internal/testsupport"
)

func TestMQTTSettingsPersistAndRedact(t *testing.T) {
	path := filepath.Join(t.TempDir(), "appdgo.sqlite")
	r, stop := testsupport.StartRuntime(t, path)
	ctx := t.Context()
	secret := "synthetic-mqtt-password"
	id, err := r.SaveMQTTSettings(ctx, appdgo.MQTTSettingsInput{
		Host: "localhost", Port: 8883, TLS: true, Username: "test-user", Password: &secret,
		DiscoveryPrefix: "test_discovery", BirthTopic: "test_discovery/status",
	})
	if err != nil {
		t.Fatal(err)
	}
	if op := testsupport.WaitOperation(t, r, id); op.Status != "completed" {
		t.Fatalf("save MQTT settings: %+v", op)
	}
	if _, err := r.SaveMQTTSettings(ctx, appdgo.MQTTSettingsInput{}); err == nil {
		t.Fatal("an obsolete settings revision was accepted")
	}
	stop()
	r, _ = testsupport.StartRuntime(t, path)
	view, err := r.MQTTSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if view.Revision != 1 || view.Host != "localhost" || view.DiscoveryPrefix != "test_discovery" ||
		view.BirthTopic != "test_discovery/status" || view.Port != 8883 || !view.TLS || !view.PasswordConfigured {
		t.Fatalf("unexpected restored MQTT settings: %+v", view)
	}
	encoded, err := json.Marshal(testsupport.Snapshot(t, r))
	if err != nil {
		t.Fatal(err)
	}
	if view.Password != "" || strings.Contains(string(encoded), secret) {
		t.Fatal("MQTT password was exposed through a settings read")
	}
	cleared := ""
	id, err = r.SaveMQTTSettings(ctx, appdgo.MQTTSettingsInput{ExpectedRevision: 1, Password: &cleared})
	if err != nil {
		t.Fatal(err)
	}
	if op := testsupport.WaitOperation(t, r, id); op.Status != "completed" {
		t.Fatalf("clear MQTT password: %+v", op)
	}
	view, err = r.MQTTSettings(ctx)
	if err != nil || view.PasswordConfigured {
		t.Fatalf("password clearing failed, configured=%t, err=%v", view.PasswordConfigured, err)
	}
}

func TestPublishedEntityRegistration(t *testing.T) {
	r, _ := testsupport.StartRuntime(t, filepath.Join(t.TempDir(), "appdgo.sqlite"))
	register := func(id string, output appdgo.PublishedEntitySpec) error {
		return testsupport.RegisterApp(r, t.Context(), appdgo.AppSpec{ID: id,
			Initialize:        func(*appdgo.AppContext) error { return nil },
			PublishedEntities: []appdgo.PublishedEntitySpec{output},
		})
	}
	if err := register("a-b", appdgo.PublishedEntitySpec{Component: "sensor", Key: "reading", Name: "Reading"}); err != nil {
		t.Fatal(err)
	}
	if err := register("a_b", appdgo.PublishedEntitySpec{Component: "sensor", Key: "reading", Name: "Other Reading"}); err == nil {
		t.Fatal("normalized duplicate entity ID was accepted")
	}
	if err := register("alarm", appdgo.PublishedEntitySpec{Component: "switch", Key: "flag", Name: "Flag"}); err == nil {
		t.Fatal("a switch without a command handler was accepted")
	}
}
