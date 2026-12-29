package alarm_test

import (
	"bytes"
	"encoding/json"
	"image"
	"image/jpeg"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"appdgo"
	"appdgo/apps/alarm"
	"appdgo/internal/testsupport"
	"appdgo/internal/web"
)

func TestAlarmMQTTArmedSensorNames(t *testing.T) {
	input, _ := manifest(t)
	spec, err := alarm.Type().New(input.ID, input.Config)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"day_armed":   "binary_sensor.appd_alarm_day_armed",
		"night_armed": "binary_sensor.appd_alarm_night_armed",
	}
	if len(spec.PublishedEntities) != len(want) {
		t.Fatalf("unexpected Alarm MQTT entities: %+v", spec.PublishedEntities)
	}
	for _, entity := range spec.PublishedEntities {
		if entity.Component != "binary_sensor" || want[entity.Key] != entity.EntityID {
			t.Fatalf("unexpected MQTT declaration: %+v", entity)
		}
	}
}

func TestL2AndL3QueueFrigatePhotosWithoutBlockingAlarm(t *testing.T) {
	h := newScenario(t, date(t, 8, 0, 0), nil)
	var jpegBytes bytes.Buffer
	if err := jpeg.Encode(&jpegBytes, image.NewGray(image.Rect(0, 0, 24, 16)), nil); err != nil {
		t.Fatal(err)
	}
	lookup := make(chan struct{}, 2)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	at := date(t, 8, 29, 0).Unix()
	frigate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/events":
			lookup <- struct{}{}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			if r.URL.Query().Get("label") != "person" || r.URL.Query().Has("camera") {
				t.Error("expected a person search across all cameras")
			}
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": "newer", "camera": "doorway", "label": "person", "start_time": at, "end_time": at + 3, "has_snapshot": true},
				{"id": "older", "camera": "garage", "label": "person", "start_time": at - 5, "end_time": at - 1, "has_snapshot": true},
			})
		case "/api/events/newer/snapshot.jpg", "/api/events/older/snapshot.jpg":
			_, _ = w.Write(jpegBytes.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(frigate.Close)
	t.Cleanup(unblock)
	id, err := h.Runtime.SaveFrigateSettings(t.Context(), appdgo.FrigateInput{URL: frigate.URL})
	if err != nil {
		t.Fatal(err)
	}
	waitCompleted(t, h.Runtime, id)
	h.leave()
	h.nextNotice(t, "info", "low", "Household away")
	h.route(t)
	h.nextNotice(t, "info", "low", "z1")
	select {
	case <-lookup:
	case <-time.After(3 * time.Second):
		t.Fatal("L2 never queued a Frigate lookup")
	}
	h.motion("z4")
	h.Advance(30*time.Second+200*time.Millisecond, true)
	h.WaitForState(bell, "on")
	h.Advance(60*time.Second+200*time.Millisecond, true)
	h.WaitForState(siren, "on")
	select {
	case <-lookup:
	case <-time.After(3 * time.Second):
		t.Fatal("L3 did not queue its own Frigate lookup while L2 was waiting")
	}
	unblock()

	photos := make([]alarmPhotoNotice, 0, 4)
	for range 4 {
		select {
		case photo := <-h.photos:
			if !bytes.Equal(photo.jpeg, jpegBytes.Bytes()) {
				t.Fatal("PageFire attachment bytes did not match Frigate")
			}
			photos = append(photos, photo)
		case <-time.After(3 * time.Second):
			t.Fatalf("received only %d photo notifications", len(photos))
		}
	}
	var starts, followups int
	for _, photo := range photos {
		if photo.event.Event == "start" && photo.event.Severity == "high" {
			starts++
		}
		if photo.event.Event == "info" && photo.event.Severity == "low" {
			followups++
		}
	}
	if starts != 1 || followups != 2 {
		t.Fatalf("unexpected PageFire photo notification levels: %d emergency starts, %d ordinary follow-ups", starts, followups)
	}
}

func TestDashboardTestImageSendsOnlyNewestPersonSnapshot(t *testing.T) {
	page, err := fs.ReadFile(alarm.Type().Dashboard, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	_, after, ok := strings.Cut(string(page), `data-notification-test="pagefire">Test PageFire</button>`)
	if !ok || !strings.HasPrefix(strings.TrimSpace(after), `<button type="button" data-notification-test="image">Test Image</button>`) {
		t.Fatal("Test Image should immediately follow Test PageFire")
	}

	now := date(t, 8, 0, 0)
	h := newScenario(t, now, func(config map[string]any) {
		config["notifications"] = map[string]bool{}
	})
	ui := (&web.Server{Runtime: h.Runtime}).Handler()
	request := func(want int) appdgo.Operation {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "http://localhost:8080/api/apps/"+instance+"/test-notification/image", nil)
		req.Header.Set("X-AppDGo", "1")
		res := httptest.NewRecorder()
		ui.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("Test Image returned %d, want %d: %s", res.Code, want, res.Body)
		}
		if want != http.StatusAccepted {
			return appdgo.Operation{}
		}
		var result struct {
			ID string `json:"operation_id"`
		}
		if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil || result.ID == "" {
			t.Fatalf("invalid operation response: %s", res.Body)
		}
		return testsupport.WaitOperation(t, h.Runtime, result.ID)
	}
	request(http.StatusUnprocessableEntity)
	var jpegBytes bytes.Buffer
	if err := jpeg.Encode(&jpegBytes, image.NewGray(image.Rect(0, 0, 24, 16)), nil); err != nil {
		t.Fatal(err)
	}
	var empty atomic.Bool
	var downloads atomic.Int32
	frigate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/events":
			q := r.URL.Query()
			after, _ := strconv.ParseFloat(q.Get("after"), 64)
			before, _ := strconv.ParseFloat(q.Get("before"), 64)
			if before-after != 86400 || q.Get("label") != "person" || q.Has("camera") || q.Get("sort") != "date_desc" {
				t.Errorf("unexpected Frigate test lookup: %v", q)
			}
			if empty.Load() {
				_, _ = w.Write([]byte("[]"))
				return
			}
			newer, older := now.Add(-time.Hour).Unix(), now.Add(-2*time.Hour).Unix()
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": "newer", "camera": "doorway", "label": "person", "start_time": newer, "end_time": newer + 3, "has_snapshot": true},
				{"id": "older", "camera": "garage", "label": "person", "start_time": older, "end_time": older + 3, "has_snapshot": true},
			})
		case "/api/events/newer/snapshot.jpg":
			downloads.Add(1)
			_, _ = w.Write(jpegBytes.Bytes())
		default:
			t.Errorf("unexpected Frigate test request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(frigate.Close)
	id, err := h.Runtime.SaveFrigateSettings(t.Context(), appdgo.FrigateInput{URL: frigate.URL})
	if err != nil {
		t.Fatal(err)
	}
	waitCompleted(t, h.Runtime, id)
	if op := request(http.StatusAccepted); op.Status != "acknowledged" {
		t.Fatalf("PageFire image test: %+v", op)
	}
	notice := h.nextNotice(t, "info", "low", "doorway")
	if notice.Summary != "AppDGo alarm test image" || downloads.Load() != 1 {
		t.Fatalf("unexpected image test notification: %+v", notice)
	}
	select {
	case photo := <-h.photos:
		if photo.event != notice || !bytes.Equal(photo.jpeg, jpegBytes.Bytes()) {
			t.Fatal("test notification did not contain the newest JPEG")
		}
	default:
		t.Fatal("test notification omitted the JPEG")
	}
	empty.Store(true)
	if op := request(http.StatusAccepted); op.Status != "failed" || !strings.Contains(op.Error, "no saved person snapshot") {
		t.Fatalf("empty image test: %+v", op)
	}
	select {
	case extra := <-h.notices:
		t.Fatalf("unexpected extra test notification: %+v", extra)
	default:
	}
	h.leave()
	request(http.StatusConflict)
}
