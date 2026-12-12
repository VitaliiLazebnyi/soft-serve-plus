package git

import (
	"strings"
	"testing"
)

func TestIsObjectID(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		s    string
		want bool
	}{
		{"sha1 zeros", strings.Repeat("0", 40), true},
		{"sha256 f", strings.Repeat("f", 64), true},
		{"sha1 digits and letters", "fcf7087e732bfe3c25328248a9bf8c3ccd85bed4", true},
		{"upper-case sha1", strings.Repeat("F", 40), false},
		{"mixed case", "fCf7087e732bfe3c25328248a9bf8c3ccd85bed4", false},
		{"sha1 length minus one", strings.Repeat("0", 39), false},
		{"length between sizes", strings.Repeat("0", 50), false},
		{"sha256 length plus one", strings.Repeat("0", 65), false},
		{"non-hex letter", strings.Repeat("g", 40), false},
		{"surrounding space", " " + strings.Repeat("0", 40), false},
		{"trailing newline", strings.Repeat("0", 40) + "\n", false},
		{"empty", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := IsObjectID(tc.s); got != tc.want {
				t.Errorf("IsObjectID(%q) = %v, want %v", tc.s, got, tc.want)
			}
		})
	}
}
