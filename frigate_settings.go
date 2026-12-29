package appdgo

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"

	"appdgo/internal/model"
	"appdgo/internal/storage"
)

type FrigateInput struct {
	ExpectedRevision int64   `json:"expected_revision"`
	URL              string  `json:"url"`
	TelegramChat     string  `json:"telegram_chat_id"`
	TelegramToken    *string `json:"telegram_bot_token,omitempty"`
}

type FrigateView struct {
	Revision                int64  `json:"revision"`
	URL                     string `json:"url"`
	TelegramChat            string `json:"telegram_chat_id"`
	TelegramTokenConfigured bool   `json:"telegram_bot_token_configured"`
}

var telegramTokenPattern = regexp.MustCompile(`^[0-9]{1,20}:[A-Za-z0-9_-]{1,128}$`)
var telegramChatPattern = regexp.MustCompile(`^-?[0-9]{1,20}$`)
var frigateVersionPattern = regexp.MustCompile(`^\d+\.\d+\.\d+`)

func frigateURL(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") ||
		u.User != nil || strings.ContainsAny(raw, "?#") {
		return "", errors.New("Frigate needs an HTTP(S) base URL without credentials, query or fragment")
	}
	return raw, nil
}

func (r *Runtime) FrigateSettings(ctx context.Context) (FrigateView, error) {
	v, err := r.call(ctx, func() (any, error) {
		s := r.frigate
		return FrigateView{s.Revision, s.URL, s.TelegramChat, s.TelegramToken != ""}, nil
	})
	if err != nil {
		return FrigateView{}, err
	}
	return v.(FrigateView), nil
}

func (r *Runtime) SaveFrigateSettings(ctx context.Context, in FrigateInput) (string, error) {
	if in.TelegramToken != nil {
		token := strings.TrimSpace(*in.TelegramToken)
		in.TelegramToken = &token
	}
	v, err := r.call(ctx, func() (any, error) {
		if in.ExpectedRevision != r.frigate.Revision {
			return nil, storage.ErrConflict
		}
		s := model.FrigateSettings{
			URL: strings.TrimSpace(in.URL), TelegramChat: strings.TrimSpace(in.TelegramChat), TelegramToken: r.frigate.TelegramToken,
		}
		if s.URL != "" {
			var err error
			s.URL, err = frigateURL(s.URL)
			if err != nil {
				return nil, err
			}
		}
		if in.TelegramToken != nil {
			s.TelegramToken = *in.TelegramToken
		}
		if s.TelegramChat != "" && !telegramChatPattern.MatchString(s.TelegramChat) {
			return nil, errors.New("Telegram chat ID must be numeric")
		}
		if s.TelegramToken != "" && !telegramTokenPattern.MatchString(s.TelegramToken) {
			return nil, errors.New("invalid Telegram bot token")
		}
		return r.persist("save_frigate_settings", func(db *sql.DB) (any, error) {
			return storage.SaveFrigate(db, s, in.ExpectedRevision)
		}, func(result storage.Result) { r.frigate = result.Value.(model.FrigateSettings) })
	})
	if err != nil {
		return "", err
	}
	return v.(string), nil
}

func (r *Runtime) TestFrigateConnection(ctx context.Context, rawURL string) (string, error) {
	base, err := frigateURL(rawURL)
	if err != nil {
		return "", err
	}
	v, err := r.call(ctx, func() (any, error) {
		if r.frigateTesting {
			return nil, ErrBusy
		}
		id, err := r.newOperation("test_frigate_connection")
		if err != nil {
			return nil, err
		}
		r.frigateTesting = true
		r.progress(id, "testing")
		r.networkWorkers.Add(1)
		go func() {
			defer r.networkWorkers.Done()
			ctx, cancel := context.WithTimeout(r.ctx, 5*time.Second)
			defer cancel()
			client := newNotificationClient()
			defer client.CloseIdleConnections()
			version, err := readFrigate(ctx, client, base+"/api/version", 1024)
			if err == nil && !frigateVersionPattern.MatchString(strings.TrimSpace(string(version))) {
				err = errors.New("the endpoint did not return a Frigate version")
			}
			select {
			case r.probeResults <- probeResult{id: id, err: err, frigate: true}:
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
