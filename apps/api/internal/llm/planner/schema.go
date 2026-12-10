package planner

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Schema is the CrawlPlan JSON schema sent with the request. Every object
// has additionalProperties false and lists all its properties as required;
// it has no numeric minimum/maximum (the server clamps instead).
var Schema = json.RawMessage(`{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "additionalProperties": false,
  "required": ["platforms", "region", "queries", "subreddits", "youtube_channels", "ig_accounts", "hashtags", "date_from", "limits"],
  "properties": {
    "platforms": {"type": "array", "items": {"type": "string", "enum": ["youtube", "instagram", "reddit"]}},
    "region": {
      "type": "object",
      "additionalProperties": false,
      "required": ["level", "name"],
      "properties": {
        "level": {"type": "string", "enum": ["country", "state", "district", "city", "locality"]},
        "name": {"type": "string"}
      }
    },
    "queries": {"type": "array", "items": {"type": "string"}},
    "subreddits": {"type": "array", "items": {"type": "string"}},
    "youtube_channels": {"type": "array", "items": {"type": "string"}},
    "ig_accounts": {"type": "array", "items": {"type": "string"}},
    "hashtags": {"type": "array", "items": {"type": "string"}},
    "date_from": {"type": ["string", "null"]},
    "limits": {
      "type": "object",
      "additionalProperties": false,
      "required": ["max_pages", "max_items"],
      "properties": {
        "max_pages": {"type": "integer"},
        "max_items": {"type": "integer"}
      }
    }
  }
}`)

var (
	compileOnce sync.Once
	compiled    *jsonschema.Schema
	compileErr  error
)

func schema() (*jsonschema.Schema, error) {
	compileOnce.Do(func() {
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(Schema))
		if err != nil {
			compileErr = err
			return
		}
		c := jsonschema.NewCompiler()
		if err := c.AddResource("crawl_plan.json", doc); err != nil {
			compileErr = err
			return
		}
		compiled, compileErr = c.Compile("crawl_plan.json")
	})
	return compiled, compileErr
}

// CheckSchema validates raw model output against Schema.
func CheckSchema(raw []byte) error {
	sch, err := schema()
	if err != nil {
		return fmt.Errorf("compile plan schema: %w", err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("plan is not JSON: %w", err)
	}
	if err := sch.Validate(inst); err != nil {
		return fmt.Errorf("plan does not match the schema: %w", err)
	}
	return nil
}
