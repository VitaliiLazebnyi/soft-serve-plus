package repo

import (
	"testing"

	"github.com/charmbracelet/soft-serve/git"
)

// The title is the first line of the message, sanitised.
func TestLogItemTitle(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, message, want string }{
		{"multi-line", "subject\n\nbody line\nmore", "subject"},
		{"empty", "", ""},
		{"CRLF", "subject\r\nbody", "subject"},
		{"no newline", "subject only", "subject only"},
		{"leading newline", "\nbody", ""},
		{"escape sequence", "sub\x1b[31mject\nbody", "subject"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			item := LogItem{&git.Commit{Message: tc.message}}
			if got := item.Title(); got != tc.want {
				t.Errorf("Title() = %q, want %q", got, tc.want)
			}
			if got := item.FilterValue(); got != tc.want {
				t.Errorf("FilterValue() = %q, want %q", got, tc.want)
			}
		})
	}
	if got := (LogItem{}).Title(); got != "" {
		t.Errorf("Title() of an item without a commit = %q, want empty", got)
	}
}
