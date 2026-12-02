package storage

import (
	"appdgo/internal/model"
	"database/sql"
)

func (s *Store) LoadDashboardLayout() ([]model.DashboardPlacement, error) {
	rows, err := s.DB.Query(`SELECT instance_id,hidden FROM dashboard_layout ORDER BY position,instance_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []model.DashboardPlacement
	for rows.Next() {
		var entry model.DashboardPlacement
		if err := rows.Scan(&entry.ID, &entry.Hidden); err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

func SaveDashboardLayout(db *sql.DB, entries []model.DashboardPlacement) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM dashboard_layout`); err != nil {
		return err
	}
	for position, entry := range entries {
		if _, err := tx.Exec(`INSERT INTO dashboard_layout(instance_id,position,hidden) VALUES(?,?,?)`, entry.ID, position, entry.Hidden); err != nil {
			return err
		}
	}
	return tx.Commit()
}
