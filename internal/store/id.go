package store

import (
	"crypto/rand"
	"encoding/hex"
)

// NewID returns a random 128-bit identifier (UUIDv4-shaped, hex encoded).
// It is a plain random id: OneLook never needs to parse it back.
func NewID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand failing is fatal-ish; the caller would rather see a panic
		// than an empty primary key silently colliding.
		panic("store: crypto/rand unavailable: " + err.Error())
	}
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant 10
	return hex.EncodeToString(b[:])
}
