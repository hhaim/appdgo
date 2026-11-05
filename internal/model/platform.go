package model

import "encoding/json"

type AppConfig struct {
	ID            string          `json:"id"`
	Type          string          `json:"type"`
	Name          string          `json:"name"`
	Enabled       bool            `json:"enabled"`
	SchemaVersion int             `json:"schema_version"`
	Revision      int64           `json:"revision"`
	Config        json.RawMessage `json:"config"`
}

type PageFireSettings struct {
	SchemaVersion int    `json:"schema_version"`
	Revision      int64  `json:"revision"`
	URL           string `json:"url"`
	Key           string `json:"-"`
	Enabled       bool   `json:"enabled"`
}
