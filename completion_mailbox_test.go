package appdgo

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"appdgo/internal/model"
)

func TestCompletionMailboxWaitsForSpaceAndPreservesOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &Runtime{mailbox: make(chan func(), 1)}
		var delivered []int
		firstPosted := make(chan bool, 1)
		secondPosted := make(chan bool, 1)
		go func() {
			firstPosted <- r.postCompletion(t.Context(), func() { delivered = append(delivered, 1) })
			secondPosted <- r.postCompletion(t.Context(), func() { delivered = append(delivered, 2) })
		}()
		if !<-firstPosted {
			t.Fatal("first completion was not queued")
		}
		synctest.Wait()
		select {
		case <-secondPosted:
			t.Fatal("post returned while the mailbox was full")
		default:
		}
		(<-r.mailbox)()
		if !<-secondPosted {
			t.Fatal("waiting completion was not queued after space became available")
		}
		(<-r.mailbox)()
		if !slices.Equal(delivered, []int{1, 2}) {
			t.Fatalf("completion order = %v, want [1 2]", delivered)
		}
	})
}

func TestCompletionMailboxShutdownReleasesBlockedPost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &Runtime{mailbox: make(chan func(), 1)}
		r.mailbox <- func() {}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		posted := make(chan bool, 1)
		go func() {
			posted <- r.postCompletion(ctx, func() { t.Error("canceled completion ran") })
		}()
		synctest.Wait()
		select {
		case <-posted:
			t.Fatal("post returned before shutdown")
		default:
		}
		cancel()
		if <-posted {
			t.Fatal("post reported success despite shutdown and a full mailbox")
		}
		if len(r.mailbox) != 1 {
			t.Fatal("shutdown changed the buffered completion")
		}
	})
}

func TestNotificationAdmissionWithFullCompletionMailbox(t *testing.T) {
	r, err := NewWithCommandLimits(filepath.Join(t.TempDir(), "mailbox.sqlite"), CommandLimits{
		MaxOutstanding: 1, MaxPayloadBytes: maxSDKPayload,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer r.store.Close()
	if cap(r.mailbox) >= DefaultCommandLimits().MaxOutstanding {
		t.Fatal("mailbox did not use the configured command limit")
	}
	for range cap(r.mailbox) {
		r.mailbox <- func() {}
	}
	r.pagefire = model.PageFireSettings{Enabled: true}
	event := PageFireEvent{EventID: "test", IncidentKey: "test", Event: "info", Summary: "Test only"}
	if _, err := r.notify(event); err != nil {
		t.Fatalf("full mailbox prevented app admission: %v", err)
	}
	if _, err := r.notify(event); !errors.Is(err, ErrBusy) {
		t.Fatalf("second app submission error = %v, want ErrBusy", err)
	}
	if _, err := r.notifyService(event); err != nil {
		t.Fatalf("full mailbox prevented reserved service admission: %v", err)
	}
}

func TestNotificationMailboxAcrossExecutionReplacement(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var event PageFireEvent
		if err := json.NewDecoder(req.Body).Decode(&event); err != nil {
			t.Errorf("decode notification: %v", err)
			http.Error(w, "invalid notification", http.StatusBadRequest)
			return
		}
		if event.EventID == "app" {
			close(started)
			select {
			case <-release:
			case <-req.Context().Done():
				return
			}
		}
		_ = json.NewEncoder(w).Encode(pageFireReceipt{EventID: event.EventID, Status: "applied"})
	}))
	t.Cleanup(server.Close)
	r, err := New(filepath.Join(t.TempDir(), "notifications.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	go r.Run(ctx)
	t.Cleanup(func() {
		cancel()
		select {
		case <-r.Done():
		case <-time.After(5 * time.Second):
			t.Error("runtime shutdown timed out")
		}
	})
	app, err := r.call(ctx, func() (any, error) {
		r.pagefire = model.PageFireSettings{URL: server.URL, Key: "fake", Enabled: true}
		return r.notify(PageFireEvent{EventID: "app", IncidentKey: "test", Event: "info", Summary: "Test only"})
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("app notification did not reach the worker")
	}

	completed := make(chan OperationResult, 1)
	_, err = r.call(ctx, func() (any, error) {
		id, err := r.notifyService(PageFireEvent{EventID: "service", IncidentKey: "test", Event: "info", Summary: "Test only"})
		if err != nil {
			return nil, err
		}
		r.replaceExecution()
		r.completions[id] = completionRecord{owner: "system", callback: func(_ *AppContext, result OperationResult) {
			completed <- result
		}}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	close(release)
	select {
	case result := <-completed:
		if result.Status != "acknowledged" {
			t.Fatalf("service notification did not survive execution replacement: %+v", result)
		}
	case <-ctx.Done():
		t.Fatal("service notification did not complete")
	}
	_, err = r.call(ctx, func() (any, error) {
		id := app.(string)
		if r.commandLeases[id] != nil || r.status.CommandsDiscarded != 1 {
			t.Error("stale notification result did not release its lease and count as discarded")
		}
		if op := r.operations[id]; op.Status != "unknown" || len(op.Result) != 0 {
			t.Errorf("stale receipt changed the old operation: %+v", op)
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
