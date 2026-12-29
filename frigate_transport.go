package appdgo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const frigatePageSize = 50
const maxFrigateJPEG = 5 << 20

var frigateEventID = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]{0,127}$`)

type frigateDetection struct {
	ID          string  `json:"id"`
	Camera      string  `json:"camera"`
	Label       string  `json:"label"`
	Start       float64 `json:"start_time"`
	End         float64 `json:"end_time"`
	HasSnapshot bool    `json:"has_snapshot"`
}

type frigatePhoto struct {
	id, camera string
	at         time.Time
	jpeg       []byte
}

func readFrigate(ctx context.Context, client *http.Client, endpoint string, limit int64) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, errors.New("invalid Frigate endpoint")
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, errors.New("Frigate request failed or timed out")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Frigate returned HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil || len(body) == 0 || int64(len(body)) > limit {
		return nil, errors.New("Frigate response was unreadable, empty or too large")
	}
	return body, nil
}

func visitFrigatePhotos(ctx context.Context, client *http.Client, job frigateNotificationJob, visit func(frigatePhoto) bool) error {
	unixSeconds := func(t time.Time) float64 { return float64(t.UnixMicro()) / 1e6 }
	after, before := unixSeconds(job.at.Add(-job.lookback)), unixSeconds(job.at)
	filters := url.Values{
		"label": {"person"}, "has_snapshot": {"1"}, "in_progress": {"0"},
		"include_thumbnails": {"0"}, "sort": {"date_desc"}, "limit": {strconv.Itoa(frigatePageSize)},
		"after": {strconv.FormatFloat(after, 'f', -1, 64)}, "before": {strconv.FormatFloat(before, 'f', -1, 64)},
	}
	seen := make(map[string]bool)
	failures := 0
	for offset := 0; ; offset += frigatePageSize {
		filters.Set("offset", strconv.Itoa(offset))
		body, err := readFrigate(ctx, client, job.frigate.URL+"/api/events?"+filters.Encode(), 1<<20)
		if err != nil {
			return err
		}
		var detections []frigateDetection
		if err := json.Unmarshal(body, &detections); err != nil || detections == nil || len(detections) > frigatePageSize {
			return errors.New("Frigate returned an invalid event list")
		}
		newIDs := 0
		for _, event := range detections {
			if seen[event.ID] || !frigateEventID.MatchString(event.ID) {
				continue
			}
			seen[event.ID] = true
			newIDs++
			if !event.HasSnapshot || event.Label != "person" || event.Start < after || event.Start > before || event.End < event.Start {
				continue
			}
			photo, err := fetchFrigatePhoto(ctx, client, job.frigate.URL, event)
			if err != nil {
				failures++
				continue
			}
			if !visit(photo) {
				return ctx.Err()
			}
		}
		if len(detections) < frigatePageSize {
			break
		}
		if newIDs == 0 {
			return errors.New("Frigate repeated a full event page")
		}
	}
	if failures > 0 {
		return fmt.Errorf("%d Frigate JPEGs were unavailable or invalid", failures)
	}
	return nil
}

func fetchFrigatePhoto(ctx context.Context, client *http.Client, base string, event frigateDetection) (frigatePhoto, error) {
	body, err := readFrigate(ctx, client, base+"/api/events/"+event.ID+"/snapshot.jpg", maxFrigateJPEG)
	if err != nil {
		return frigatePhoto{}, err
	}
	config, err := jpeg.DecodeConfig(bytes.NewReader(body))
	if err != nil || config.Width < 1 || config.Height < 1 || config.Width > 8192 || config.Height > 8192 ||
		config.Width*config.Height > 16_000_000 {
		return frigatePhoto{}, errors.New("invalid or oversized Frigate JPEG")
	}
	if _, err := jpeg.Decode(bytes.NewReader(body)); err != nil {
		return frigatePhoto{}, errors.New("invalid Frigate JPEG data")
	}
	camera := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, event.Camera)
	return frigatePhoto{id: event.ID, camera: limitText(camera, 128),
		at: time.UnixMicro(int64(event.Start * 1e6)), jpeg: body}, nil
}

func (photo frigatePhoto) description(location *time.Location) string {
	return fmt.Sprintf("Frigate photo: %s · %s", photo.camera, photo.at.In(location).Format(time.RFC3339))
}

func eventWithPhoto(event PageFireEvent, photo frigatePhoto, location *time.Location) PageFireEvent {
	if photo.jpeg == nil {
		return event
	}
	line := photo.description(location)
	if event.Details != "" {
		line = "\n" + line
	}
	if len(event.Details)+len(line) <= 10000 {
		event.Details += line
	}
	return event
}
