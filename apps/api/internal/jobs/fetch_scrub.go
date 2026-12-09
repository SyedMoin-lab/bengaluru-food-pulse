package jobs

import (
	"bytes"
	"encoding/json"

	"bengaluru-food-pulse/api/internal/pipeline"
)

// authorKeys are JSON fields that carry an author's handle or identity in
// Arctic Shift and Instagram Graph responses. Snapshots
// store raw API bodies, so these values are replaced by
// pipeline.AuthorHash before the body is written: raw handles are never
// stored, not even inside a snapshot.
var authorKeys = map[string]bool{
	// Arctic Shift (Reddit objects)
	"author": true, "author_fullname": true,
	// Instagram media
	"username": true,
}

// scrubAuthors returns body with every author field hashed. Bodies that are
// not JSON are returned unchanged; so are JSON bodies without author fields.
func scrubAuthors(body []byte, salt, platform string) []byte {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber() // keep ids and epoch numbers exact
	var v any
	if err := dec.Decode(&v); err != nil {
		return body
	}
	if !scrubValue(v, salt, platform) {
		return body
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return body
	}
	return bytes.TrimRight(buf.Bytes(), "\n")
}

func scrubValue(v any, salt, platform string) bool {
	changed := false
	switch x := v.(type) {
	case map[string]any:
		for k, val := range x {
			if authorKeys[k] {
				if s, ok := val.(string); ok {
					if h := pipeline.AuthorHash(salt, platform, s); h != "" {
						x[k] = h
						changed = true
					}
				}
				continue
			}
			if scrubValue(val, salt, platform) {
				changed = true
			}
		}
	case []any:
		for _, e := range x {
			if scrubValue(e, salt, platform) {
				changed = true
			}
		}
	}
	return changed
}
