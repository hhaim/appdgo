package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"appdgo"
	"gopkg.in/yaml.v3"
)

const instanceYAMLType = "application/yaml"

// instanceYAML is the reusable definition. Identity and revision belong to
// each saved instance and are assigned when a copy is created.
type instanceYAML struct {
	Name          string                        `yaml:"name" json:"name"`
	Type          string                        `yaml:"type" json:"type"`
	Enabled       bool                          `yaml:"enabled" json:"enabled"`
	RoomName      string                        `yaml:"room_name,omitempty" json:"room_name,omitempty"`
	Tags          []string                      `yaml:"tags,omitempty" json:"tags,omitempty"`
	SchemaVersion int                           `yaml:"schema_version,omitempty" json:"schema_version,omitempty"`
	SliderRanges  map[string]appdgo.SliderRange `yaml:"slider_ranges,omitempty" json:"slider_ranges,omitempty"`
	Config        map[string]any                `yaml:"config" json:"config"`
}

type bulkInstanceYAML struct {
	Instances []struct {
		ID           string `yaml:"id"`
		instanceYAML `yaml:",inline"`
	} `yaml:"instances"`
}

func decodeYAML(w http.ResponseWriter, r *http.Request, doc any) error {
	// YAML indentation and quoting can make the export larger than its JSON.
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	d := yaml.NewDecoder(r.Body)
	d.KnownFields(true)
	if err := d.Decode(doc); err != nil {
		return errors.New("invalid instance YAML: " + err.Error())
	}
	if d.Decode(new(yaml.Node)) != io.EOF {
		return errors.New("instance YAML must contain one document")
	}
	return nil
}

func decodeInstanceYAML(w http.ResponseWriter, r *http.Request) (instanceYAML, error) {
	var doc instanceYAML
	if err := decodeYAML(w, r, &doc); err != nil {
		return doc, err
	}
	if strings.TrimSpace(doc.Name) == "" || strings.TrimSpace(doc.Type) == "" {
		return doc, errors.New("instance YAML requires a name and app type")
	}
	if doc.Config == nil {
		doc.Config = map[string]any{}
	}
	return doc, nil
}

func instanceJSON(value any) (json.RawMessage, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, errors.New("instance configuration must contain JSON-compatible YAML values")
	}
	return data, nil
}

func (doc instanceYAML) input() (appdgo.InstanceInput, error) {
	if doc.Config == nil {
		doc.Config = map[string]any{}
	}
	config, err := instanceJSON(doc.Config)
	return appdgo.InstanceInput{
		Name: doc.Name, Type: doc.Type, Enabled: doc.Enabled, RoomName: doc.RoomName,
		Tags: doc.Tags, SchemaVersion: doc.SchemaVersion, SliderRanges: doc.SliderRanges, Config: config,
	}, err
}

func (s *Server) importInstancesYAML(w http.ResponseWriter, r *http.Request, preview bool) (any, error) {
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType != instanceYAMLType {
		return nil, errors.New("bulk import requires Content-Type: application/yaml")
	}
	var doc bulkInstanceYAML
	if err := decodeYAML(w, r, &doc); err != nil {
		return nil, err
	}
	inputs := make([]appdgo.InstanceInput, 0, len(doc.Instances))
	for _, entry := range doc.Instances {
		in, err := entry.input()
		if err != nil {
			return nil, fmt.Errorf("instance %q: %w", entry.ID, err)
		}
		in.ID = entry.ID
		inputs = append(inputs, in)
	}
	return s.Runtime.ImportInstances(r.Context(), inputs, preview)
}

func previewInstanceYAML(w http.ResponseWriter, r *http.Request) (any, error) {
	doc, err := decodeInstanceYAML(w, r)
	if err != nil {
		return nil, err
	}
	return instanceJSON(doc)
}

func (s *Server) exportInstanceYAML(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	instance, err := s.Runtime.SavedInstance(ctx, r.PathValue("id"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	doc := instanceYAML{
		Name: instance.Name, Type: instance.Type, Enabled: instance.Enabled, RoomName: instance.RoomName,
		Tags: instance.Tags, SchemaVersion: instance.SchemaVersion, SliderRanges: instance.SliderRanges,
	}
	if err := json.Unmarshal(instance.Config, &doc.Config); err != nil {
		s.writeError(w, err)
		return
	}
	body, err := yaml.Marshal(doc)
	if err != nil {
		s.writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", instanceYAMLType)
	w.Header().Set("Content-Disposition", `attachment; filename="`+instance.ID+`.yaml"`)
	w.Write(body)
}
