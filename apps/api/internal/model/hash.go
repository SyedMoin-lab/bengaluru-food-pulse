package model

import "crypto/sha256"

// RawHash is the fetch-time change detector: sha256 over title and raw body.
// It decides whether an upsert bumps items.version. The process job computes
// the separate content_hash over normalized text for deduplication.
func RawHash(title, body string) []byte {
	h := sha256.New()
	h.Write([]byte(title))
	h.Write([]byte{0})
	h.Write([]byte(body))
	return h.Sum(nil)
}

// SHA256 returns the sha256 of b (snapshot content address).
func SHA256(b []byte) []byte {
	s := sha256.Sum256(b)
	return s[:]
}
