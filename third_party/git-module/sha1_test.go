// Copyright 2020 The Gogs Authors. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package git

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSHA1_Equal(t *testing.T) {
	tests := []struct {
		s1     *SHA1
		s2     interface{}
		expVal bool
	}{
		{
			s1:     MustIDFromString("fcf7087e732bfe3c25328248a9bf8c3ccd85bed4"),
			s2:     "fcf7087e732bfe3c25328248a9bf8c3ccd85bed4",
			expVal: true,
		}, {
			s1:     MustIDFromString("fcf7087e732bfe3c25328248a9bf8c3ccd85bed4"),
			s2:     EmptyID,
			expVal: false,
		},

		{
			s1:     MustIDFromString("fcf7087e732bfe3c25328248a9bf8c3ccd85bed4"),
			s2:     MustIDFromString("fcf7087e732bfe3c25328248a9bf8c3ccd85bed4").Bytes(),
			expVal: true,
		}, {
			s1:     MustIDFromString("fcf7087e732bfe3c25328248a9bf8c3ccd85bed4"),
			s2:     MustIDFromString(EmptyID).Bytes(),
			expVal: false,
		},

		{
			s1:     MustIDFromString("fcf7087e732bfe3c25328248a9bf8c3ccd85bed4"),
			s2:     MustIDFromString("fcf7087e732bfe3c25328248a9bf8c3ccd85bed4"),
			expVal: true,
		}, {
			s1:     MustIDFromString("fcf7087e732bfe3c25328248a9bf8c3ccd85bed4"),
			s2:     MustIDFromString(EmptyID),
			expVal: false,
		},

		{
			s1:     MustIDFromString("fcf7087e732bfe3c25328248a9bf8c3ccd85bed4"),
			s2:     []byte(EmptyID),
			expVal: false,
		},

		{
			s1:     MustIDFromString(sha256ID),
			s2:     sha256ID,
			expVal: true,
		}, {
			s1:     MustIDFromString(sha256ID),
			s2:     MustIDFromString(sha256ID),
			expVal: true,
		}, {
			s1:     MustIDFromString(sha256ID),
			s2:     MustIDFromString(sha256ID).Bytes(),
			expVal: true,
		}, {
			// A SHA-1 ID never equals a SHA-256 one, even one that
			// starts with the same bytes.
			s1:     MustIDFromString(sha256ID[:40]),
			s2:     MustIDFromString(sha256ID),
			expVal: false,
		}, {
			s1:     MustIDFromString(sha256ID),
			s2:     MustIDFromString(EmptyIDSHA256),
			expVal: false,
		},
	}
	for _, test := range tests {
		t.Run("", func(t *testing.T) {
			assert.Equal(t, test.expVal, test.s1.Equal(test.s2))
		})
	}
}

const sha256ID = "6f5a4e2b4f0b8d6e1e7a6c1f4f2c9d9b3b5b8f1c2d3e4f5a6b7c8d9e0f1a2b3c"

func TestNewID(t *testing.T) {
	sha, err := NewID([]byte("000000"))
	assert.ErrorIs(t, err, ErrIDLength)
	assert.Nil(t, sha)
}

func TestNewIDFromString(t *testing.T) {
	sha, err := NewIDFromString("000000")
	assert.ErrorIs(t, err, ErrIDLength)
	assert.Nil(t, sha)

	sha, err = NewIDFromString(sha256ID)
	assert.NoError(t, err)
	assert.Equal(t, sha256ID, sha.String())
	assert.Len(t, sha.Bytes(), 32)

	sha, err = NewIDFromString("fcf7087e732bfe3c25328248a9bf8c3ccd85bed4")
	assert.NoError(t, err)
	assert.Equal(t, "fcf7087e732bfe3c25328248a9bf8c3ccd85bed4", sha.String())
	assert.Len(t, sha.Bytes(), 20)
}

func TestNewIDFromStringNotHex(t *testing.T) {
	sha, err := NewIDFromString(strings.Repeat("zz", 20))
	assert.Error(t, err)
	assert.Nil(t, sha)
}

// A truncated SHA-256 must not pass as a SHA-1 ID.
func TestMustIDPanicsOnInvalid(t *testing.T) {
	assert.Panics(t, func() { MustIDFromString(sha256ID[:62]) })
	assert.Panics(t, func() { MustIDFromString(strings.Repeat("zz", 20)) })
	assert.Panics(t, func() { MustIDFromString("") })
	assert.Panics(t, func() { MustID(make([]byte, 31)) })
	assert.NotPanics(t, func() { MustIDFromString(sha256ID) })
	assert.NotPanics(t, func() { MustID(make([]byte, 20)) })
}
