package storage

import (
	"errors"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"appdgo/internal/model"
)

func TestRevisionConflictAndFailedWritePreserveSettings(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "settings.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	value := model.Settings{URL: "http://localhost:8123", AccessToken: "secret", Timezone: "UTC"}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() { defer wg.Done(); _, err := SaveSettings(s.DB, value, 0); results <- err }()
	}
	wg.Wait()
	close(results)
	var successes, conflicts int
	for err := range results {
		if err == nil {
			successes++
		} else if errors.Is(err, ErrConflict) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("successes %d conflicts %d", successes, conflicts)
	}
	if _, err = s.DB.Exec(`PRAGMA query_only=ON`); err != nil {
		t.Fatal(err)
	}
	value.URL = "http://different:8123"
	if _, err := SaveSettings(s.DB, value, 1); err == nil {
		t.Fatal("write unexpectedly succeeded")
	}
	saved, _, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if saved.Revision != 1 || saved.URL != "http://localhost:8123" {
		t.Fatal("failed save changed committed settings")
	}
}
func TestNewerSchemaIsNotDowngraded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.sqlite")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.DB.Exec(`PRAGMA user_version=` + strconv.Itoa(latestSchemaVersion+1)); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err := Open(path); err == nil {
		s.Close()
		t.Fatal("future schema was accepted")
	}
}
