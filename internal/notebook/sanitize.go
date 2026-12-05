package notebook

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// SanitizeRawValue recursively sanitizes all string values in raw JSON,
// preserving key order, field presence, and all non-string values exactly.
func SanitizeRawValue(raw json.RawMessage, sanitize func(string) string) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return raw, nil
	}
	switch trimmed[0] {
	case '"':
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return nil, err
		}
		return json.Marshal(sanitize(s))
	case '{':
		fields, err := parseOrderedObject(trimmed)
		if err != nil {
			return nil, err
		}
		for i, f := range fields {
			fields[i].Value, err = SanitizeRawValue(f.Value, sanitize)
			if err != nil {
				return nil, err
			}
		}
		return marshalOrderedObject(fields)
	case '[':
		elements, err := parseRawArray(trimmed)
		if err != nil {
			return nil, err
		}
		for i, e := range elements {
			elements[i], err = SanitizeRawValue(e, sanitize)
			if err != nil {
				return nil, err
			}
		}
		return marshalRawArray(elements), nil
	default:
		return raw, nil
	}
}

// ImageFunc returns the replacement, as base64, of a binary image of a cell;
// where says which one, such as "output 0" or "attachment a.png".
type ImageFunc func(where, mime, data string) (string, error)

// IsBinaryImage reports whether a MIME bundle holds the type as base64 image
// data rather than text.
func IsBinaryImage(mime string) bool {
	return strings.HasPrefix(mime, "image/") && mime != "image/svg+xml"
}

// SanitizeCellRaw applies targeted sanitization to a cell's raw JSON.
// Only source, metadata, attachments and output fields are sanitized;
// structural fields (cell_type, id, execution_count) pass through unchanged.
// Binary images go to image instead of sanitize.
func SanitizeCellRaw(raw json.RawMessage, sanitize func(string) string, image ImageFunc) (json.RawMessage, error) {
	fields, err := parseOrderedObject(raw)
	if err != nil {
		return nil, err
	}
	for i, f := range fields {
		switch f.Key {
		case "source":
			fields[i].Value, err = SanitizeRawValue(f.Value, sanitize)
		case "metadata":
			fields[i].Value, err = SanitizeRawValue(f.Value, sanitize)
		case "attachments":
			fields[i].Value, err = sanitizeAttachmentsRaw(f.Value, sanitize, image)
		case "outputs":
			fields[i].Value, err = sanitizeOutputsRaw(f.Value, sanitize, image)
		}
		if err != nil {
			return nil, err
		}
	}
	return marshalOrderedObject(fields)
}

// SanitizeRawTopField sanitizes a top-level field in the notebook's raw JSON.
func (nb *Notebook) SanitizeRawTopField(key string, sanitize func(string) string) {
	for i, f := range nb.rawTop {
		if f.Key == key {
			sanitized, err := SanitizeRawValue(f.Value, sanitize)
			if err == nil {
				nb.rawTop[i].Value = sanitized
			}
			return
		}
	}
}

func sanitizeOutputsRaw(raw json.RawMessage, sanitize func(string) string, image ImageFunc) (json.RawMessage, error) {
	outputs, err := parseRawArray(raw)
	if err != nil {
		return nil, err
	}
	for i, outRaw := range outputs {
		fields, err := parseOrderedObject(outRaw)
		if err != nil {
			return nil, err
		}
		for j, f := range fields {
			switch f.Key {
			case "text", "traceback", "evalue":
				fields[j].Value, err = SanitizeRawValue(f.Value, sanitize)
			case "data":
				fields[j].Value, err = sanitizeMimeBundleRaw(f.Value, sanitize, image, fmt.Sprintf("output %d", i))
			}
			if err != nil {
				return nil, err
			}
		}
		outputs[i], err = marshalOrderedObject(fields)
		if err != nil {
			return nil, err
		}
	}
	return marshalRawArray(outputs), nil
}

func sanitizeAttachmentsRaw(raw json.RawMessage, sanitize func(string) string, image ImageFunc) (json.RawMessage, error) {
	fields, err := parseOrderedObject(raw)
	if err != nil {
		return nil, err
	}
	for i, f := range fields {
		fields[i].Value, err = sanitizeMimeBundleRaw(f.Value, sanitize, image, "attachment "+f.Key)
		if err != nil {
			return nil, err
		}
	}
	return marshalOrderedObject(fields)
}

func sanitizeMimeBundleRaw(raw json.RawMessage, sanitize func(string) string, image ImageFunc, where string) (json.RawMessage, error) {
	fields, err := parseOrderedObject(raw)
	if err != nil {
		return nil, err
	}
	for i, f := range fields {
		if !IsBinaryImage(f.Key) {
			fields[i].Value, err = SanitizeRawValue(f.Value, sanitize)
			if err != nil {
				return nil, err
			}
			continue
		}
		var data NBSource
		if err := json.Unmarshal(f.Value, &data); err != nil {
			return nil, fmt.Errorf("%s %s: %w", where, f.Key, err)
		}
		original := strings.Join(data, "")
		replaced, err := image(where, f.Key, original)
		if err != nil {
			return nil, err
		}
		if replaced == original {
			continue
		}
		if fields[i].Value, err = json.Marshal(replaced); err != nil {
			return nil, err
		}
	}
	return marshalOrderedObject(fields)
}
