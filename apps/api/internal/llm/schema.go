package llm

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

var schemaCache sync.Map // sha256(schema) -> *jsonschema.Schema

// compileSchema compiles (and caches) a JSON Schema document.
func compileSchema(schema json.RawMessage) (*jsonschema.Schema, error) {
	sum := sha256.Sum256(schema)
	key := hex.EncodeToString(sum[:])
	if s, ok := schemaCache.Load(key); ok {
		return s.(*jsonschema.Schema), nil
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schema))
	if err != nil {
		return nil, fmt.Errorf("parse schema: %w", err)
	}
	c := jsonschema.NewCompiler()
	url := "mem://schema/" + key + ".json"
	if err := c.AddResource(url, doc); err != nil {
		return nil, fmt.Errorf("add schema: %w", err)
	}
	s, err := c.Compile(url)
	if err != nil {
		return nil, fmt.Errorf("compile schema: %w", err)
	}
	schemaCache.Store(key, s)
	return s, nil
}

// ValidateJSON checks that out is one JSON value satisfying schema and
// returns it compacted. Failures wrap ErrInvalidOutput.
func ValidateJSON(schema json.RawMessage, out []byte) (json.RawMessage, error) {
	s, err := compileSchema(schema)
	if err != nil {
		return nil, err
	}
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(out))
	if err != nil {
		return nil, fmt.Errorf("%w: not JSON: %v", ErrInvalidOutput, err)
	}
	if err := s.Validate(v); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidOutput, err)
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, out); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidOutput, err)
	}
	return buf.Bytes(), nil
}

// userPayload is the single user message both clients send: trusted
// structured input plus, for extraction, the scraped text JSON-encoded in
// untrusted_content.
func userPayload(req JSONRequest) ([]byte, error) {
	m := map[string]any{"input": req.Input}
	if req.Untrusted != "" {
		m["untrusted_content"] = req.Untrusted
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("encode user payload: %w", err)
	}
	return b, nil
}
