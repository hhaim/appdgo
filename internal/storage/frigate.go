package storage

import (
	"database/sql"
	"errors"

	"appdgo/internal/model"
)

func (s *Store) LoadFrigate() (model.FrigateSettings, error) {
	var settings model.FrigateSettings
	err := s.DB.QueryRow(`SELECT revision, url, telegram_chat_id, telegram_bot_token FROM frigate_settings WHERE id=1`).
		Scan(&settings.Revision, &settings.URL, &settings.TelegramChat, &settings.TelegramToken)
	if errors.Is(err, sql.ErrNoRows) {
		return settings, nil
	}
	return settings, err
}

func SaveFrigate(db *sql.DB, settings model.FrigateSettings, expected int64) (model.FrigateSettings, error) {
	tx, err := db.Begin()
	if err != nil {
		return settings, err
	}
	defer tx.Rollback()
	var current int64
	err = tx.QueryRow(`SELECT revision FROM frigate_settings WHERE id=1`).Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return settings, err
	}
	if current != expected {
		return settings, ErrConflict
	}
	settings.Revision = current + 1
	_, err = tx.Exec(`INSERT INTO frigate_settings(id, revision, url, telegram_chat_id, telegram_bot_token) VALUES(1,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET revision=excluded.revision, url=excluded.url,
telegram_chat_id=excluded.telegram_chat_id, telegram_bot_token=excluded.telegram_bot_token`,
		settings.Revision, settings.URL, settings.TelegramChat, settings.TelegramToken)
	if err != nil {
		return settings, err
	}
	return settings, tx.Commit()
}
