package connection

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
)

type Tool struct {
	Name         string          `json:"name"`
	Title        string          `json:"title"`
	Description  string          `json:"description"`
	InputSchema  json.RawMessage `json:"inputSchema"`
	OutputSchema json.RawMessage `json:"outputSchema"`
	Annotations  json.RawMessage `json:"annotations"`
	Pin          string          `json:"pin,omitempty"`
}

// Descriptor returns the exact bytes covered by the review pin.
func (t Tool) Descriptor() ([]byte, error) {
	return t.canonicalDescriptor()
}

// Return the same schema bytes on every page covered by a review pin.
func (t *Tool) canonicalDescriptor() ([]byte, error) {
	t.Pin = ""
	for _, field := range []*json.RawMessage{&t.InputSchema, &t.OutputSchema, &t.Annotations} {
		if *field == nil && field != &t.InputSchema {
			continue
		}
		if !json.Valid(*field) {
			return nil, ErrInvalidList
		}
		d := json.NewDecoder(bytes.NewReader(*field))
		d.UseNumber()
		var value map[string]any
		if d.Decode(&value) != nil || value == nil && field == &t.InputSchema {
			return nil, ErrInvalidList
		}
		data, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		*field = data
	}
	return json.Marshal(t)
}

func (t *Tool) pin() (int, error) {
	data, err := t.canonicalDescriptor()
	if err != nil || t.Name == "" {
		return 0, ErrInvalidList
	}
	if len(data) > 1<<20 {
		return 0, ErrLimit
	}
	t.Pin = fmt.Sprintf("%x", sha256.Sum256(data))
	return len(data), nil
}
