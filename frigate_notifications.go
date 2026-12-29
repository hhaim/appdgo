package appdgo

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"appdgo/internal/model"
)

// FrigateNotification selects the destinations for an alarm and its photos.
// PageFire sends attachments to Pushover using its configured integration.
type FrigateNotification struct {
	Event    PageFireEvent
	PageFire bool
	Telegram bool
}

type frigateNotificationJob struct {
	notificationJob
	ctx         context.Context
	frigate     model.FrigateSettings
	at          time.Time
	lookback    time.Duration
	pageFire    bool
	telegram    bool
	singleImage bool
}

// NotifyWithFrigateSnapshots queues one worker lookup for both destinations.
// The boolean reports whether this operation owns Telegram delivery. Otherwise
// the caller may use its usual Telegram text route. For a PageFire event the
// completion reports the primary event receipt, before photo follow-ups finish.
func (c *AppContext) NotifyWithFrigateSnapshots(in FrigateNotification, lookback time.Duration, done Completion) (OperationHandle, bool, error) {
	return c.notifyWithFrigateSnapshots(in, lookback, false, done)
}

// NotifyPageFireWithFrigateImage queues a single recent person JPEG. Completion
// reports a failure if no JPEG could be retrieved or PageFire rejects it.
func (c *AppContext) NotifyPageFireWithFrigateImage(event PageFireEvent, lookback time.Duration, done Completion) (OperationHandle, error) {
	id, _, err := c.notifyWithFrigateSnapshots(FrigateNotification{Event: event, PageFire: true}, lookback, true, done)
	return id, err
}

func (c *AppContext) notifyWithFrigateSnapshots(in FrigateNotification, lookback time.Duration, singleImage bool, done Completion) (OperationHandle, bool, error) {
	event, err := c.prepareNotification(in.Event)
	if err != nil {
		return "", false, err
	}
	if lookback <= 0 {
		return "", false, errors.New("Frigate snapshot lookback must be positive")
	}
	if event.Event != "start" && event.Event != "info" {
		return "", false, errors.New("Frigate snapshot notifications require a start or info event")
	}
	if err := validatePageFireEvent(&event); err != nil {
		return "", false, err
	}
	r := c.runtime
	app := r.apps[c.owner]
	if app == nil {
		return "", false, errors.New("Frigate notifications require an app context")
	}
	fallback := func() (OperationHandle, bool, error) {
		if singleImage {
			return "", false, ErrBusy
		}
		if !in.PageFire {
			return "", false, nil
		}
		id, err := r.notify(event)
		if err != nil {
			return "", false, err
		}
		return c.notificationHandle(id, done), false, nil
	}
	settings := r.frigate
	if singleImage {
		if settings.URL == "" {
			return "", false, errors.New("set the Frigate base URL in Settings first")
		}
		if !r.pagefire.Enabled {
			return "", false, errors.New("enable PageFire notifications in Settings first")
		}
	}
	telegram := in.Telegram && settings.TelegramToken != "" && settings.TelegramChat != ""
	if settings.URL == "" || (!telegram && (!in.PageFire || !r.pagefire.Enabled)) {
		return fallback()
	}
	id, err := r.newExecutionOperation("frigate_notification")
	if err != nil {
		return fallback()
	}
	body, _ := json.Marshal(event)
	if err := r.reserveCommand(id, len(body)+len(settings.URL)+len(settings.TelegramToken)); err != nil {
		r.rollbackCommand(id)
		return fallback()
	}
	if app.frigateContext == nil || app.frigateContext.Err() != nil {
		parent := r.sessionContext
		if parent == nil {
			parent = r.ctx
		}
		app.frigateContext, app.cancelFrigate = context.WithCancel(parent)
	}
	job := frigateNotificationJob{
		notificationJob: notificationJob{epoch: r.epoch, id: id, settings: r.pagefire, event: event},
		ctx:             app.frigateContext, frigate: settings, at: r.now().In(r.location), lookback: lookback,
		pageFire: in.PageFire, telegram: telegram, singleImage: singleImage,
	}
	select {
	case r.frigateJobs <- job:
		return c.notificationHandle(id, done), telegram, nil
	default:
		r.rollbackCommand(id)
		if !singleImage {
			r.log("Frigate notification queue is busy; using text delivery")
		}
		return fallback()
	}
}

func runFrigateNotifications(ctx context.Context, jobs <-chan frigateNotificationJob, results chan<- notificationResult) {
	client := newNotificationClient()
	defer client.CloseIdleConnections()
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-jobs:
			processFrigateNotification(ctx, client, "https://api.telegram.org", job, results)
		}
	}
}

func processFrigateNotification(workerCtx context.Context, client *http.Client, telegramURL string, job frigateNotificationJob, results chan<- notificationResult) {
	publish := func(result notificationResult) {
		result.id, result.epoch = job.id, job.epoch
		select {
		case results <- result:
		case <-workerCtx.Done():
		}
	}
	ctx, cancel := context.WithTimeout(job.ctx, 2*time.Minute)
	defer cancel()
	if ctx.Err() != nil {
		publish(notificationResult{status: "cancelled", error: "obsolete automation execution"})
		return
	}
	if job.singleImage {
		publish(sendFirstFrigateImage(ctx, client, job))
		return
	}
	photos := make(chan frigatePhoto)
	lookupDone := make(chan error, 1)
	go func() {
		defer close(photos)
		lookupDone <- visitFrigatePhotos(ctx, client, job, func(photo frigatePhoto) bool {
			select {
			case photos <- photo:
				return true
			case <-ctx.Done():
				return false
			}
		})
	}()

	firstPhotoDeadline := time.NewTimer(2 * time.Second)
	var first frigatePhoto
	select {
	case first = <-photos:
	case <-firstPhotoDeadline.C:
	case <-ctx.Done():
	}
	firstPhotoDeadline.Stop()
	if job.pageFire {
		if job.settings.Enabled {
			primary := job.notificationJob
			primary.event = eventWithPhoto(primary.event, first, job.at.Location())
			result := sendNotification(ctx, client, primary, first.jpeg)
			if first.jpeg != nil && (result.httpStatus == http.StatusBadRequest || result.httpStatus == http.StatusRequestEntityTooLarge ||
				result.httpStatus == http.StatusUnsupportedMediaType) {
				// These responses reject the attachment before recording the event.
				result = sendNotification(ctx, client, job.notificationJob, nil)
			}
			publish(result)
		} else {
			publish(notificationResult{status: "failed", error: "PageFire notifications are disabled"})
		}
	}

	var telegramErr error
	if job.telegram {
		// A plain alert is timely even when Frigate has not returned a photo yet.
		if first.jpeg == nil {
			telegramErr = sendTelegramNotification(ctx, client, telegramURL, job, nil)
		}
	}
	var album []frigatePhoto
	var albumBytes, found, pageFireFailures, telegramSent int
	flushAlbum := func() {
		if len(album) == 0 {
			return
		}
		if err := sendTelegramNotification(ctx, client, telegramURL, job, album); err != nil {
			telegramErr = err
		} else {
			telegramSent += len(album)
		}
		clear(album)
		album, albumBytes = album[:0], 0
	}
	addPhoto := func(photo frigatePhoto) {
		found++
		if job.telegram {
			if len(album) == 10 || albumBytes+len(photo.jpeg) > 16<<20 {
				flushAlbum()
			}
			album = append(album, photo)
			albumBytes += len(photo.jpeg)
		}
	}
	if first.jpeg != nil {
		addPhoto(first)
		first = frigatePhoto{}
	}
	for photo := range photos {
		if ctx.Err() != nil {
			break
		}
		if job.pageFire && job.settings.Enabled {
			followup := job.notificationJob
			digest := sha256.Sum256([]byte(job.event.EventID + "\x00" + photo.id))
			followup.event.EventID = fmt.Sprintf("frigate-photo-%x", digest)
			followup.event.Event, followup.event.Severity, followup.event.RepeatIntervalSeconds = "info", "low", 0
			followup.event.Details = ""
			followup.event = eventWithPhoto(followup.event, photo, job.at.Location())
			if result := sendNotification(ctx, client, followup, photo.jpeg); result.status != "acknowledged" {
				pageFireFailures++
			}
		}
		addPhoto(photo)
	}
	lookupErr := <-lookupDone
	flushAlbum()
	if !job.pageFire {
		result := notificationResult{status: "acknowledged"}
		if telegramErr != nil {
			result.status, result.error = "failed", telegramErr.Error()
		}
		publish(result)
	}
	note := fmt.Sprintf("Frigate notification %s: %d photos, %d PageFire follow-up failures, %d photos accepted by Telegram",
		job.event.EventID, found, pageFireFailures, telegramSent)
	if lookupErr != nil {
		note += "; " + lookupErr.Error()
	}
	if telegramErr != nil {
		note += "; " + telegramErr.Error()
	}
	publish(notificationResult{backgroundLog: note})
}

func sendFirstFrigateImage(ctx context.Context, client *http.Client, job frigateNotificationJob) notificationResult {
	lookup, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var image frigatePhoto
	err := visitFrigatePhotos(lookup, client, job, func(photo frigatePhoto) bool {
		image = photo
		return false
	})
	if err != nil {
		return notificationResult{status: "failed", error: err.Error()}
	}
	if image.jpeg == nil {
		return notificationResult{status: "failed", error: "Frigate has no saved person snapshot in the requested time window"}
	}
	event := job.notificationJob
	event.event = eventWithPhoto(event.event, image, job.at.Location())
	return sendNotification(ctx, client, event, image.jpeg)
}
