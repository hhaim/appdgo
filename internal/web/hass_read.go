package web

import (
	"appdgo/internal/hass"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func (s *Server) registerHassReads(mux *http.ServeMux, wrap func(int, handler) http.HandlerFunc) {
	for _, operation := range []hass.ReadOperation{
		hass.ListIntegrations, hass.SearchEntities, hass.InspectIntegration, hass.GetStates, hass.GetHistory,
	} {
		mux.HandleFunc("GET /api/hass/"+string(operation), wrap(http.StatusOK, func(_ http.ResponseWriter, r *http.Request) (any, error) {
			query, err := hassReadQuery(operation, r.URL.Query())
			if err != nil {
				return nil, err
			}
			return s.Runtime.ReadHomeAssistant(r.Context(), query)
		}))
	}
}

func hassReadQuery(operation hass.ReadOperation, values url.Values) (hass.ReadQuery, error) {
	query := hass.ReadQuery{
		Operation: operation, Query: values.Get("query"),
		Integration: strings.TrimSpace(values.Get("integration")), EntryID: strings.TrimSpace(values.Get("entry_id")),
		DeviceID: values.Get("device_id"), Domains: values["domain"], EntityIDs: values["entity_id"],
	}
	for key, field := range map[string]*int{"limit": &query.Limit, "offset": &query.Offset} {
		if values.Has(key) {
			value, err := strconv.Atoi(values.Get(key))
			if err != nil {
				return query, errors.New(key + " must be an integer")
			}
			*field = value
		}
	}
	for key, field := range map[string]**bool{"enabled": &query.Enabled, "hidden": &query.Hidden} {
		if values.Has(key) {
			value, err := strconv.ParseBool(values.Get(key))
			if err != nil {
				return query, errors.New(key + " must be true or false")
			}
			*field = &value
		}
	}
	if operation == hass.GetHistory {
		start, startErr := time.Parse(time.RFC3339Nano, values.Get("start"))
		end, endErr := time.Parse(time.RFC3339Nano, values.Get("end"))
		if startErr != nil || endErr != nil {
			return query, errors.New("history start and end must be RFC3339 timestamps with an offset")
		}
		query.Start, query.End = start, end
	}
	return query, nil
}
