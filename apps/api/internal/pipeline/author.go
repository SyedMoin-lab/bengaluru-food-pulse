package pipeline

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// AuthorHash returns hex(HMAC-SHA256(salt, platform + ":" + handle)).
// Handles are lower-cased and trimmed first so "u/Foo" and "foo" on the same
// platform hash the same. Raw handles are never stored anywhere.
// An empty handle (deleted account) returns "".
func AuthorHash(salt, platform, handle string) string {
	h := strings.ToLower(strings.TrimSpace(handle))
	h = strings.TrimPrefix(h, "u/")
	h = strings.TrimPrefix(h, "@")
	if h == "" || h == "[deleted]" || h == "[removed]" {
		return ""
	}
	m := hmac.New(sha256.New, []byte(salt))
	m.Write([]byte(strings.ToLower(platform)))
	m.Write([]byte{':'})
	m.Write([]byte(h))
	return hex.EncodeToString(m.Sum(nil))
}
