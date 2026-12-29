package model

import "encoding/json"

type SliderRange struct {
	Min float64 `json:"min"`
	Max float64 `json:"max"`
}

type AppConfig struct {
	ID            string                 `json:"id"`
	Type          string                 `json:"type"`
	Name          string                 `json:"name"`
	RoomName      string                 `json:"room_name"`
	Tags          []string               `json:"tags"`
	SliderRanges  map[string]SliderRange `json:"slider_ranges,omitempty"`
	Enabled       bool                   `json:"enabled"`
	SchemaVersion int                    `json:"schema_version"`
	Revision      int64                  `json:"revision"`
	Config        json.RawMessage        `json:"config"`
}

type PageFireSettings struct {
	SchemaVersion int    `json:"schema_version"`
	Revision      int64  `json:"revision"`
	URL           string `json:"url"`
	Key           string `json:"-"`
	Enabled       bool   `json:"enabled"`
}

type FrigateSettings struct {
	Revision      int64  `json:"revision"`
	URL           string `json:"url"`
	TelegramChat  string `json:"telegram_chat_id"`
	TelegramToken string `json:"-"`
}
