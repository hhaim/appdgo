package alarm_test

import (
	"appdgo"
	"appdgo/internal/testsupport"
	"appdgo/internal/web"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func (h *scenario) saveNotifications(t *testing.T, prefs map[string]bool) {
	t.Helper()
	saved, err := h.Runtime.SavedInstance(t.Context(), instance)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(saved.Config, &cfg); err != nil {
		t.Fatal(err)
	}
	cfg["notifications"] = prefs
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	id, err := h.Runtime.SaveInstance(t.Context(), appdgo.InstanceInput{
		ID: saved.ID, Type: saved.Type, Name: saved.Name, Enabled: saved.Enabled,
		ExpectedRevision: saved.Revision, SchemaVersion: saved.SchemaVersion, Config: raw,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	waitCompleted(t, h.Runtime, id)
}

func TestDashboardNotificationRoutes(t *testing.T) {
	const recipient = "notify.alarm_test_chat"
	h := newScenario(t, date(t, 8, 0, 0), func(cfg map[string]any) {
		cfg["policy"].(map[string]any)["telegram_notify_entity"] = recipient
		cfg["notifications"] = map[string]bool{}
	})
	handler := (&web.Server{Runtime: h.Runtime}).Handler()
	send := func(channel string, authorised bool, want int) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "http://localhost:8080/api/apps/"+instance+"/test-notification/"+channel, nil)
		if authorised {
			req.Header.Set("X-AppDGo", "1")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("test %s returned %d, want %d: %s", channel, w.Code, want, w.Body)
		}
		if want != http.StatusAccepted {
			return ""
		}
		var accepted struct {
			ID string `json:"operation_id"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &accepted); err != nil || accepted.ID == "" {
			t.Fatalf("missing test operation: %v %s", err, w.Body)
		}
		return accepted.ID
	}
	checkTelegram := func(summary string) {
		t.Helper()
		call := h.RequireService("notify", "send_message", recipient)
		message, _ := call.Data["message"].(string)
		if !strings.Contains(message, summary) {
			t.Fatalf("want Telegram summary %q, got %q", summary, message)
		}
		if strings.ContainsAny(message, "\\_*[]()~`<>#+-=|{}.!&") {
			t.Fatalf("Telegram message contains formatting punctuation: %q", message)
		}
	}
	waitAck := func(id string) {
		t.Helper()
		if op := testsupport.WaitOperation(t, h.Runtime, id); op.Status != "acknowledged" {
			t.Fatalf("notification operation: %+v", op)
		}
	}
	send("telegram", false, http.StatusForbidden)
	telegram := send("telegram", true, http.StatusAccepted)
	checkTelegram("AppDGo alarm test notification\nAlarm armed （Armed Day）． Sample only．")
	waitAck(telegram)
	pagefire := send("pagefire", true, http.StatusAccepted)
	if notice := h.nextNotice(t, "info", "low", ""); notice.Summary != "AppDGo alarm test notification" {
		t.Fatalf("unexpected PageFire test: %+v", notice)
	}
	waitAck(pagefire)
	h.expect(t, "Disarmed", "idle", 0)
	if h.HA.State(bell) != "off" || h.HA.State(siren) != "off" {
		t.Fatal("notification tests activated an alarm output")
	}

	h.saveNotifications(t, map[string]bool{"l1": true, "telegram": true, "pagefire": true})
	h.leave()
	if notice := h.nextNotice(t, "info", "low", "Household away"); notice.Summary != "Alarm armed (Armed_day)" {
		t.Fatalf("unexpected PageFire arming summary: %q", notice.Summary)
	}
	checkTelegram("Alarm armed （Armed Day）")
	send("pagefire", true, http.StatusConflict)
	h.motion("z1")
	h.nextNotice(t, "info", "low", "z1")
	checkTelegram("Alarm Armed Day L1")
	h.motion("z2")
	h.motion("z4")
	h.Advance(30*time.Second+200*time.Millisecond, true)
	h.WaitForState(bell, "on")
	h.Advance(60*time.Second+200*time.Millisecond, true)
	h.WaitForState(siren, "on")
	for len(h.HA.ServiceCalls) > 0 {
		if call := <-h.HA.ServiceCalls; call.Domain == "notify" {
			t.Fatalf("disabled L2 or L3 sent a Telegram notification: %+v", call)
		}
	}
	select {
	case notice := <-h.notices:
		t.Fatalf("disabled L2 or L3 sent a PageFire notification: %+v", notice)
	default:
	}
	h.restart(t)
	snapshot := testsupport.ReadAppStatus[struct {
		Notifications map[string]bool `json:"notifications"`
	}](t, h.Runtime, instance)
	if !snapshot.Notifications["l1"] || snapshot.Notifications["l2"] || snapshot.Notifications["l3"] ||
		!snapshot.Notifications["telegram"] || !snapshot.Notifications["pagefire"] {
		t.Fatalf("notification switches were not restored: %+v", snapshot.Notifications)
	}
}
