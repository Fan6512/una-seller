package procurement

import (
	"bytes"
	"encoding/json"
	"io"
	"unicode/utf8"
)

// Unlike the normalized stock fixture, real order objects contain unrelated
// fields. Decode exact key spellings and integers without float conversion;
// reject duplicate keys even under ignored fields. Input is transient/bounded.
func decodeHXYObject(raw []byte) (map[string]any, error) {
	if len(raw) == 0 || len(raw) > hxyPageLimit || !utf8.Valid(raw) {
		return nil, ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	count := 0
	var read func(int) (any, error)
	read = func(depth int) (any, error) {
		count++
		if depth > 20 || count > 8192 {
			return nil, ErrInvalid
		}
		v, err := d.Token()
		if err != nil {
			return nil, ErrInvalid
		}
		switch v {
		case json.Delim('{'):
			obj := make(map[string]any)
			for d.More() {
				t, e := d.Token()
				key, ok := t.(string)
				if e != nil || !ok {
					return nil, ErrInvalid
				}
				if _, dup := obj[key]; dup {
					return nil, ErrInvalid
				}
				obj[key], e = read(depth + 1)
				if e != nil {
					return nil, e
				}
			}
			end, e := d.Token()
			if e != nil || end != json.Delim('}') {
				return nil, ErrInvalid
			}
			return obj, nil
		case json.Delim('['):
			seq := []any{}
			for d.More() {
				item, e := read(depth + 1)
				if e != nil {
					return nil, e
				}
				seq = append(seq, item)
			}
			end, e := d.Token()
			if e != nil || end != json.Delim(']') {
				return nil, ErrInvalid
			}
			return seq, nil
		default:
			return v, nil
		}
	}
	value, err := read(0)
	if err != nil {
		return nil, err
	}
	obj, ok := value.(map[string]any)
	if _, e := d.Token(); !ok || e != io.EOF {
		return nil, ErrInvalid
	}
	return obj, nil
}
