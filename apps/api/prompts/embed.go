// Package prompts embeds the versioned prompt templates. A prompt's id is its
// file name without .md (extract_v1, extract_v2); its sha256 is stored on every
// run and extraction that used it. Never edit a released prompt file: add
// a new version (extract_v3.md) instead.
package prompts

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
)

//go:embed *.md
var files embed.FS

// Prompt is one versioned template.
type Prompt struct {
	ID     string
	Text   string
	SHA256 string
}

// Get loads prompt id (e.g. "extract_v1").
func Get(id string) (Prompt, error) {
	b, err := files.ReadFile(id + ".md")
	if err != nil {
		return Prompt{}, fmt.Errorf("prompt %s: %w", id, err)
	}
	sum := sha256.Sum256(b)
	return Prompt{ID: id, Text: string(b), SHA256: hex.EncodeToString(sum[:])}, nil
}

// MustGet is Get for package-level initialization.
func MustGet(id string) Prompt {
	p, err := Get(id)
	if err != nil {
		panic(err)
	}
	return p
}
