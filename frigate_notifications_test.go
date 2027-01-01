package appdgo

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"appdgo/internal/model"
)

func TestFrigateNotificationPagesAndDeliversEveryPhoto(t *testing.T) {
	const count = frigatePageSize + 1
	at := time.Date(2026, 12, 29, 11, 0, 0, 0, time.UTC)
	var photo bytes.Buffer
	if err := jpeg.Encode(&photo, image.NewGray(image.Rect(0, 0, 16, 12)), nil); err != nil {
		t.Fatal(err)
	}
	pageRequests := make(chan int, count+1)
	frigate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/events" {
			if !strings.HasSuffix(r.URL.Path, "/snapshot.jpg") {
				t.Errorf("unexpected Frigate path %s", r.URL.Path)
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(photo.Bytes())
			return
		}
		q := r.URL.Query()
		if q.Get("label") != "person" || q.Has("camera") || q.Get("after") != strconv.FormatInt(at.Add(-10*time.Minute).Unix(), 10) ||
			q.Get("before") != strconv.FormatInt(at.Unix(), 10) || q.Get("sort") != "date_desc" {
			t.Errorf("unexpected Frigate filters: %v", q)
		}
		offset, _ := strconv.Atoi(q.Get("offset"))
		pageRequests <- offset
		var events []frigateDetection
		for i := offset; i < min(offset+frigatePageSize, count); i++ {
			events = append(events, frigateDetection{ID: fmt.Sprintf("event-%d", i), Camera: fmt.Sprintf("camera-%d", i%3), Label: "person",
				Start: float64(at.Unix() - int64(i) - 5), End: float64(at.Unix() - int64(i)), HasSnapshot: true})
		}
		_ = json.NewEncoder(w).Encode(events)
	}))
	defer frigate.Close()

	pageFireEvents := make(chan PageFireEvent, count)
	pageFire := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/events" || r.Header.Get("Authorization") != "Bearer fake-ingestion-key" {
			t.Error("unexpected PageFire request")
		}
		if err := r.ParseMultipartForm(6 << 20); err != nil {
			t.Error(err)
			http.Error(w, "multipart required", http.StatusBadRequest)
			return
		}
		defer r.MultipartForm.RemoveAll()
		var event PageFireEvent
		if err := json.Unmarshal([]byte(r.FormValue("event")), &event); err != nil {
			t.Error(err)
		}
		readTestPhoto(t, r, "image", photo.Bytes())
		pageFireEvents <- event
		_ = json.NewEncoder(w).Encode(pageFireReceipt{EventID: event.EventID, Status: "applied"})
	}))
	defer pageFire.Close()

	telegramSizes := make(chan int, count+1)
	telegram := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(16 << 20); err != nil {
			t.Error(err)
			http.Error(w, "multipart required", http.StatusBadRequest)
			return
		}
		defer r.MultipartForm.RemoveAll()
		if r.FormValue("chat_id") != "-12345" {
			t.Error("unexpected Telegram chat")
		}
		switch r.URL.Path {
		case "/bot12345:mock/sendMediaGroup":
			var media []map[string]string
			if err := json.Unmarshal([]byte(r.FormValue("media")), &media); err != nil {
				t.Error(err)
			}
			for _, item := range media {
				readTestPhoto(t, r, strings.TrimPrefix(item["media"], "attach://"), photo.Bytes())
			}
			telegramSizes <- len(media)
		case "/bot12345:mock/sendPhoto":
			readTestPhoto(t, r, "photo", photo.Bytes())
			telegramSizes <- 1
		default:
			t.Errorf("unexpected Telegram method: %s", r.URL.Path)
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer telegram.Close()

	job := frigateNotificationJob{
		notificationJob: notificationJob{
			id: "op", epoch: 1, settings: model.PageFireSettings{URL: pageFire.URL, Key: "fake-ingestion-key", Enabled: true},
			event: PageFireEvent{EventID: "alarm/start", IncidentKey: "alarm/incident", Event: "start", Severity: "high", Summary: "Alarm", RepeatIntervalSeconds: 300},
		},
		ctx: t.Context(), frigate: model.FrigateSettings{URL: frigate.URL, TelegramChat: "-12345", TelegramToken: "12345:mock"},
		at: at, lookback: 10 * time.Minute, pageFire: true, telegram: true,
	}
	var results []notificationResult
	client := newNotificationClient()
	defer client.CloseIdleConnections()
	processFrigateNotification(client, telegram.URL, job, func(result notificationResult) bool {
		if len(results) == 0 && len(pageFireEvents) != 1 {
			t.Error("primary receipt was not posted before the photo follow-ups")
		}
		results = append(results, result)
		return true
	})
	if len(results) != 2 || len(pageFireEvents) != count || len(telegramSizes) != 6 || len(pageRequests) != 2 {
		t.Fatalf("receipts=%d, PageFire=%d, Telegram requests=%d, Frigate pages=%d", len(results), len(pageFireEvents), len(telegramSizes), len(pageRequests))
	}
	if result := results[0]; result.status != "acknowledged" || result.id != "op" || result.backgroundLog != "" {
		t.Fatalf("unexpected primary result: %+v", result)
	}
	if diagnostic := results[1]; diagnostic.backgroundLog == "" || diagnostic.id != job.id || diagnostic.epoch != job.epoch {
		t.Fatalf("unexpected photo diagnostic: %+v", diagnostic)
	}
	if first, second := <-pageRequests, <-pageRequests; first != 0 || second != frigatePageSize {
		t.Fatalf("unexpected Frigate offsets: %d, %d", first, second)
	}
	ids := map[string]bool{}
	for i := range count {
		event := <-pageFireEvents
		if event.IncidentKey != "alarm/incident" || ids[event.EventID] || !strings.Contains(event.Details, "Frigate photo:") {
			t.Fatalf("unexpected PageFire event: %+v", event)
		}
		ids[event.EventID] = true
		if i == 0 {
			if event.EventID != "alarm/start" || event.Event != "start" || event.Severity != "high" {
				t.Fatalf("wrong primary event: %+v", event)
			}
		} else if event.Event != "info" || event.Severity != "low" || event.RepeatIntervalSeconds != 0 {
			t.Fatalf("supplemental image would open or repeat an incident: %+v", event)
		}
	}
	for i := range 6 {
		if got, want := <-telegramSizes, min(10, count-i*10); got != want {
			t.Fatalf("Telegram batch %d has %d images; wanted %d", i, got, want)
		}
	}
}

func TestFrigateUnavailableSendsTextToBothDestinations(t *testing.T) {
	pageFire := make(chan PageFireEvent, 1)
	telegram := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/events":
			http.Error(w, "camera service is offline", http.StatusServiceUnavailable)
		case "/api/v1/events":
			var event PageFireEvent
			if err := json.NewDecoder(r.Body).Decode(&event); err != nil || r.Header.Get("Content-Type") != "application/json" {
				t.Errorf("expected a plain PageFire event: %v", err)
			}
			pageFire <- event
			_ = json.NewEncoder(w).Encode(pageFireReceipt{EventID: event.EventID, Status: "applied"})
		case "/bot12345:mock/sendMessage":
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			telegram <- body["text"]
			_, _ = io.WriteString(w, `{"ok":true}`)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	job := frigateNotificationJob{
		notificationJob: notificationJob{
			id: "op", settings: model.PageFireSettings{URL: server.URL, Key: "fake", Enabled: true},
			event: PageFireEvent{EventID: "alarm/l2", IncidentKey: "alarm/motion", Event: "info", Severity: "mid", Summary: "Alarm L2"},
		},
		ctx: t.Context(), frigate: model.FrigateSettings{URL: server.URL, TelegramChat: "12345", TelegramToken: "12345:mock"},
		at: time.Now(), lookback: 10 * time.Minute, pageFire: true, telegram: true,
	}
	var results []notificationResult
	processFrigateNotification(server.Client(), server.URL, job, func(result notificationResult) bool {
		results = append(results, result)
		return true
	})
	if len(results) != 2 || len(pageFire) != 1 || len(telegram) != 1 {
		t.Fatalf("expected two text notifications and an operation result, got %d PageFire and %d Telegram messages", len(pageFire), len(telegram))
	}
	if pf, tg := <-pageFire, <-telegram; pf != job.event || tg != job.event.Summary {
		t.Fatalf("unexpected fallback messages: %+v, %q", pf, tg)
	}
	if result := results[0]; result.status != "acknowledged" {
		t.Fatalf("unexpected primary result: %+v", result)
	}
}

func readTestPhoto(t *testing.T, request *http.Request, field string, want []byte) {
	t.Helper()
	file, header, err := request.FormFile(field)
	if err != nil {
		t.Error(err)
		return
	}
	defer file.Close()
	body, err := io.ReadAll(file)
	if err != nil || header.Header.Get("Content-Type") != "image/jpeg" || !bytes.Equal(body, want) {
		t.Errorf("invalid JPEG part %q: err=%v", field, err)
	}
}
