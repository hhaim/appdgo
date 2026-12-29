package storage

import (
	"database/sql"
	"errors"

	"appdgo/internal/model"
)

func (s *Store) LoadMQTT() (model.MQTTSettings, error) {
	profile := model.DefaultMQTTSettings()
	err := s.DB.QueryRow(`SELECT revision, publisher_id, enabled, host, port, tls, username, password,
discovery_prefix, birth_topic FROM mqtt_settings WHERE id=1`).Scan(&profile.Revision, &profile.PublisherID,
		&profile.Enabled, &profile.Host, &profile.Port, &profile.TLS, &profile.Username, &profile.Password,
		&profile.DiscoveryPrefix, &profile.BirthTopic)
	if errors.Is(err, sql.ErrNoRows) {
		return profile, nil
	}
	return profile, err
}

func SaveMQTT(db *sql.DB, s model.MQTTSettings, expected int64) (model.MQTTSettings, error) {
	tx, err := db.Begin()
	if err != nil {
		return s, err
	}
	defer tx.Rollback()
	var current int64
	err = tx.QueryRow(`SELECT revision FROM mqtt_settings WHERE id=1`).Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return s, err
	}
	if current != expected {
		return s, ErrConflict
	}
	s.Revision = current + 1
	_, err = tx.Exec(`INSERT INTO mqtt_settings(id, revision, publisher_id, enabled, host, port, tls,
username, password, discovery_prefix, birth_topic) VALUES(1,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT(id) DO UPDATE SET revision=excluded.revision, enabled=excluded.enabled, host=excluded.host,
port=excluded.port, tls=excluded.tls, username=excluded.username, password=excluded.password,
discovery_prefix=excluded.discovery_prefix, birth_topic=excluded.birth_topic`,
		s.Revision, s.PublisherID, s.Enabled, s.Host, s.Port, s.TLS, s.Username, s.Password, s.DiscoveryPrefix, s.BirthTopic)
	if err != nil {
		return s, err
	}
	return s, tx.Commit()
}
