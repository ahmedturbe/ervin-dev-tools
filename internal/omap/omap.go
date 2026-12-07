// Package omap is a JSON object that keeps its keys in the order they were set, as Python's dict does. The page
// shows some objects in their order (the setup's kinds of app, the emulator's screens), and generated files (a
// Compose file, .edt.json) read best in a fixed order.
package omap

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
)

// Map is an ordered object; the zero value is empty and ready to use.
type Map struct {
	keys   []string
	values map[string]any
}

// New is a map of key, value pairs: New("a", 1, "b", 2).
func New(pairs ...any) *Map {
	m := &Map{}
	for i := 0; i+1 < len(pairs); i += 2 {
		m.Set(pairs[i].(string), pairs[i+1])
	}
	return m
}

// Set puts a value under a key: a new key goes last, a known one keeps its place.
func (m *Map) Set(key string, value any) *Map {
	if m.values == nil {
		m.values = map[string]any{}
	}
	if _, ok := m.values[key]; !ok {
		m.keys = append(m.keys, key)
	}
	m.values[key] = value
	return m
}

// Update sets every key of other, in its order (Python's dict.update).
func (m *Map) Update(other *Map) *Map {
	if other != nil {
		for _, key := range other.keys {
			m.Set(key, other.values[key])
		}
	}
	return m
}

func (m *Map) Get(key string) (any, bool) {
	value, ok := m.values[key]
	return value, ok
}

func (m *Map) Keys() []string { return slices.Clone(m.keys) }

func (m *Map) Len() int { return len(m.keys) }

// Clone is a shallow copy.
func (m *Map) Clone() *Map { return (&Map{}).Update(m) }

// MarshalJSON writes the keys in their order, without HTML escapes.
func (m *Map) MarshalJSON() ([]byte, error) {
	var out bytes.Buffer
	out.WriteByte('{')
	for i, key := range m.keys {
		if i > 0 {
			out.WriteByte(',')
		}
		name, err := marshal(key)
		if err != nil {
			return nil, err
		}
		value, err := marshal(m.values[key])
		if err != nil {
			return nil, err
		}
		out.Write(name)
		out.WriteByte(':')
		out.Write(value)
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

func marshal(value any) ([]byte, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimRight(out.Bytes(), "\n"), nil
}

// Indent writes a value as JSON with two spaces, the way Python's json.dumps(value, indent=2) does.
func Indent(value any) (string, error) {
	data, err := marshal(value)
	if err != nil {
		return "", err
	}
	var out bytes.Buffer
	if err := json.Indent(&out, data, "", "  "); err != nil {
		return "", err
	}
	return out.String(), nil
}

// Parse reads JSON keeping the order of every object's keys (objects become *Map) and numbers as they are written
// (json.Number), so a file can be written back with only the intended change.
func Parse(data []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	value, err := parseValue(decoder)
	if err != nil {
		return nil, err
	}
	if decoder.More() {
		return nil, errors.New("more than one JSON value")
	}
	return value, nil
}

func parseValue(decoder *json.Decoder) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return token, nil
	}
	switch delim {
	case '{':
		m := &Map{}
		for decoder.More() {
			key, err := decoder.Token()
			if err != nil {
				return nil, err
			}
			value, err := parseValue(decoder)
			if err != nil {
				return nil, err
			}
			m.Set(key.(string), value)
		}
		_, err = decoder.Token()
		return m, err
	case '[':
		list := []any{}
		for decoder.More() {
			value, err := parseValue(decoder)
			if err != nil {
				return nil, err
			}
			list = append(list, value)
		}
		_, err = decoder.Token()
		return list, err
	}
	return nil, errors.New("unexpected " + delim.String())
}
