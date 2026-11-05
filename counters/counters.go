// Copyright (c) 2020 Cisco Systems and/or its affiliates.
// Licensed under the Apache License, Version 2.0 (the "License");
// that can be found in the LICENSE file in the root of the source
// tree.
//
// Adapted from:
// https://github.com/cisco-system-traffic-generator/trex-emu/blob/master/src/emu/core/counters.go

package counters

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

const (
	ScINFO    = 0x12
	ScWARNING = 0x13
	ScERROR   = 0x14
)

type CounterRec struct {
	Counter  any    `json:"-"`
	Name     string `json:"name"`
	Help     string `json:"help"`
	Unit     string `json:"unit,omitempty"`
	DumpZero bool   `json:"zero"`
	Info     uint8  `json:"info"`
}

func NewRec(name, help, unit string, counter any) *CounterRec {
	return &CounterRec{
		Counter: counter,
		Name:    name,
		Help:    help,
		Unit:    unit,
		Info:    ScINFO,
	}
}

func NewRecInfo(name, help, unit string, info uint8, counter any) *CounterRec {
	rec := NewRec(name, help, unit, counter)
	rec.Info = info
	return rec
}

func (r *CounterRec) Value() any {
	switch value := r.Counter.(type) {
	case *uint32:
		return *value
	case *uint64:
		return *value
	case *int:
		return *value
	case *int64:
		return *value
	case *float32:
		return *value
	case *float64:
		return *value
	default:
		return nil
	}
}

func (r *CounterRec) FloatValue() (float64, bool) {
	switch value := r.Counter.(type) {
	case *uint32:
		return float64(*value), true
	case *uint64:
		return float64(*value), true
	case *int:
		return float64(*value), true
	case *int64:
		return float64(*value), true
	case *float32:
		return float64(*value), true
	case *float64:
		return *value, true
	default:
		return 0, false
	}
}

func (r *CounterRec) IsZero() bool {
	value, ok := r.FloatValue()
	return ok && value == 0
}

func (r *CounterRec) IsValid() bool {
	return r.DumpZero || !r.IsZero()
}

func (r *CounterRec) ClearValue() {
	switch value := r.Counter.(type) {
	case *uint32:
		*value = 0
	case *uint64:
		*value = 0
	case *int:
		*value = 0
	case *int64:
		*value = 0
	case *float32:
		*value = 0
	case *float64:
		*value = 0
	}
}

func (r *CounterRec) MarshalValue() []byte {
	payload := struct {
		Counter any `json:"cnt"`
	}{Counter: r.Value()}
	out, _ := json.Marshal(payload)
	return out
}

func (r *CounterRec) MarshalMetaAndVal() []byte {
	out, _ := json.Marshal(struct {
		*CounterRec
		Value any `json:"value"`
	}{CounterRec: r, Value: r.Value()})
	return out
}

type CounterOp interface {
	PreUpdate()
}

type CounterDb struct {
	Name string        `json:"name"`
	Vec  []*CounterRec `json:"meta"`
	IOpt CounterOp     `json:"-"`
}

func NewCounterDb(name string) *CounterDb {
	return &CounterDb{Name: name, Vec: []*CounterRec{}}
}

func (db *CounterDb) Add(counter *CounterRec) {
	db.Vec = append(db.Vec, counter)
}

func (db *CounterDb) PreUpdate() {
	if db.IOpt != nil {
		db.IOpt.PreUpdate()
	}
}

func (db *CounterDb) MarshalValues(zero bool) map[string]any {
	out := make(map[string]any)
	db.PreUpdate()
	for _, rec := range db.Vec {
		if zero || rec.IsValid() {
			out[rec.Name] = rec.Value()
		}
	}
	return out
}

func (db *CounterDb) ClearValues() {
	db.PreUpdate()
	for _, rec := range db.Vec {
		rec.ClearValue()
	}
}

func (db *CounterDb) MarshalMeta() []byte {
	out, _ := json.Marshal(db)
	return out
}

type CounterDbVec struct {
	Name      string       `json:"name"`
	Vec       []*CounterDb `json:"vec"`
	validator map[string]int
}

func NewCounterDbVec(name string) *CounterDbVec {
	return &CounterDbVec{
		Name:      name,
		Vec:       []*CounterDb{},
		validator: make(map[string]int),
	}
}

func (vec *CounterDbVec) Add(db *CounterDb) {
	if _, ok := vec.validator[db.Name]; ok {
		panic(fmt.Sprintf("same counter db key is added twice %s", db.Name))
	}
	vec.validator[db.Name] = 1
	vec.Vec = append(vec.Vec, db)
}

func (vec *CounterDbVec) AddVec(other *CounterDbVec) {
	for _, db := range other.Vec {
		vec.Add(db)
	}
}

func (vec *CounterDbVec) ClearValues() {
	for _, db := range vec.Vec {
		db.ClearValues()
	}
}

func (vec *CounterDbVec) MarshalValues(zero bool) map[string]any {
	out := make(map[string]any)
	for _, db := range vec.Vec {
		values := db.MarshalValues(zero)
		if len(values) > 0 {
			out[db.Name] = values
		}
	}
	return out
}

func (vec *CounterDbVec) MarshalValuesMask(zero bool, mask []string) map[string]any {
	allowed := make(map[string]struct{}, len(mask))
	for _, name := range mask {
		allowed[name] = struct{}{}
	}
	out := make(map[string]any)
	for _, db := range vec.Vec {
		if _, ok := allowed[db.Name]; !ok {
			continue
		}
		values := db.MarshalValues(zero)
		if len(values) > 0 {
			out[db.Name] = values
		}
	}
	return out
}

func (vec *CounterDbVec) MarshalMeta() map[string]any {
	out := make(map[string]any)
	for _, db := range vec.Vec {
		out[db.Name] = db
	}
	return out
}

func (vec *CounterDbVec) Prometheus(zero bool) string {
	return vec.PrometheusLabels(zero, nil)
}

// PrometheusLabels retains the source cdb format while identifying individual
// app instances with escaped labels rather than sanitized instance names.
func (vec *CounterDbVec) PrometheusLabels(zero bool, labels map[string]string) string {
	var b strings.Builder
	keys := make([]string, 0, len(labels))
	for key := range labels {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var labelParts []string
	for _, key := range keys {
		value := strings.ReplaceAll(labels[key], "\\", "\\\\")
		value = strings.ReplaceAll(value, "\n", "\\n")
		value = strings.ReplaceAll(value, "\"", "\\\"")
		labelParts = append(labelParts, key+"=\""+value+"\"")
	}
	suffix := ""
	if len(labelParts) > 0 {
		suffix = "{" + strings.Join(labelParts, ",") + "}"
	}
	for _, db := range vec.Vec {
		db.PreUpdate()
		for _, rec := range db.Vec {
			if !zero && !rec.IsValid() {
				continue
			}
			value, ok := rec.FloatValue()
			if !ok {
				continue
			}
			name := prometheusName(vec.Name, db.Name, rec.Name)
			help := escapePrometheusHelp(firstNonEmpty(rec.Help, rec.Name))
			typ := "gauge"
			if strings.HasSuffix(rec.Name, "_total") {
				typ = "counter"
			}
			b.WriteString("# HELP ")
			b.WriteString(name)
			b.WriteByte(' ')
			b.WriteString(help)
			b.WriteByte('\n')
			b.WriteString("# TYPE ")
			b.WriteString(name)
			b.WriteByte(' ')
			b.WriteString(typ)
			b.WriteByte('\n')
			b.WriteString(name)
			b.WriteString(suffix)
			b.WriteByte(' ')
			b.WriteString(formatPrometheusValue(value))
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func prometheusName(parts ...string) string {
	var out []string
	for _, part := range parts {
		clean := sanitizePrometheusIdent(part)
		if clean != "" {
			out = append(out, clean)
		}
	}
	name := strings.Join(out, "_")
	if name == "" {
		return "counter"
	}
	if name[0] >= '0' && name[0] <= '9' {
		return "_" + name
	}
	return name
}

func sanitizePrometheusIdent(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	var b strings.Builder
	lastUnderscore := false
	for _, r := range value {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_'
		if !ok {
			r = '_'
		}
		if r == '_' {
			if lastUnderscore {
				continue
			}
			lastUnderscore = true
		} else {
			lastUnderscore = false
		}
		b.WriteRune(r)
	}
	return strings.Trim(b.String(), "_")
}

func escapePrometheusHelp(value string) string {
	value = strings.ReplaceAll(value, "\\", "\\\\")
	return strings.ReplaceAll(value, "\n", "\\n")
}

func formatPrometheusValue(value float64) string {
	return strconv.FormatFloat(value, 'f', -1, 64)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
