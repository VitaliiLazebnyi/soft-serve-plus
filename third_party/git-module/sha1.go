// Copyright 2015 The Gogs Authors. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package git

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// EmptyID is an ID with empty SHA-1 hash.
const EmptyID = "0000000000000000000000000000000000000000"

// EmptyIDSHA256 is an ID with empty SHA-256 hash.
const EmptyIDSHA256 = "0000000000000000000000000000000000000000000000000000000000000000"

// Object ID sizes in bytes: SHA-1 and SHA-256.
const (
	sizeSHA1   = 20
	sizeSHA256 = 32
)

// ErrIDLength is wrapped by the error NewID and NewIDFromString return for a
// value of the wrong length. Callers match it with errors.Is; its text is
// not a contract and may be reworded.
var ErrIDLength = errors.New("invalid ID length")

// SHA1 is the hash of a Git object: SHA-1 in a SHA-1 repository, SHA-256 in
// a SHA-256 one. The name is kept from upstream.
type SHA1 struct {
	bytes [sizeSHA256]byte
	n     int // sizeSHA1 or sizeSHA256

	str     string
	strOnce sync.Once
}

// Bytes returns the raw hash, 20 or 32 bytes long.
func (s *SHA1) Bytes() []byte {
	return append([]byte(nil), s.bytes[:s.size()]...)
}

func (s *SHA1) size() int {
	if s.n == 0 {
		return sizeSHA1
	}
	return s.n
}

// Equal returns true if s2 has the same hash as s. It supports a hex string,
// []byte, [20]byte, [32]byte and *SHA1.
func (s *SHA1) Equal(s2 interface{}) bool {
	switch v := s2.(type) {
	case string:
		return v == s.String()
	case []byte:
		return string(v) == string(s.bytes[:s.size()])
	case [sizeSHA1]byte:
		return s.size() == sizeSHA1 && string(v[:]) == string(s.bytes[:sizeSHA1])
	case [sizeSHA256]byte:
		return s.size() == sizeSHA256 && v == s.bytes
	case *SHA1:
		return v != nil && v.size() == s.size() && v.bytes == s.bytes
	}
	return false
}

// String returns string (hex) representation of the hash.
func (s *SHA1) String() string {
	s.strOnce.Do(func() {
		s.str = hex.EncodeToString(s.bytes[:s.size()])
	})
	return s.str
}

// MustID returns a new ID from a 20- or 32-byte slice. It panics for any
// other length, so use it only with a value known to be valid, never with
// git's output or user input; use NewID there.
func MustID(b []byte) *SHA1 {
	id, err := NewID(b)
	if err != nil {
		panic(err)
	}
	return id
}

// NewID returns a new ID from a 20-byte (SHA-1) or 32-byte (SHA-256) slice.
func NewID(b []byte) (*SHA1, error) {
	if len(b) != sizeSHA1 && len(b) != sizeSHA256 {
		return nil, fmt.Errorf("%w: want 20 or 32 bytes, have %d", ErrIDLength, len(b))
	}
	var id SHA1
	id.n = len(b)
	copy(id.bytes[:], b)
	return &id, nil
}

// MustIDFromString returns a new ID from a hex string of length 40 or 64. It
// panics for any other input, so use it only with a value known to be valid,
// never with git's output or user input; use NewIDFromString there.
func MustIDFromString(s string) *SHA1 {
	id, err := NewIDFromString(s)
	if err != nil {
		panic(err)
	}
	return id
}

// NewIDFromString returns a new ID from a hex string of length 40 (SHA-1) or
// 64 (SHA-256).
func NewIDFromString(s string) (*SHA1, error) {
	s = strings.TrimSpace(s)
	if len(s) != 2*sizeSHA1 && len(s) != 2*sizeSHA256 {
		return nil, fmt.Errorf("%w: want 40 or 64 hex digits, have %d", ErrIDLength, len(s))
	}
	b, err := hex.DecodeString(s)
	if err != nil {
		return nil, err
	}
	return NewID(b)
}
