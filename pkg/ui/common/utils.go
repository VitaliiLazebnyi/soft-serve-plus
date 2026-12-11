package common

import (
	"fmt"
	"net"
	"net/url"
	"strings"

	"github.com/charmbracelet/soft-serve/pkg/proto"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"

	"github.com/charmbracelet/x/ansi"
)

// TruncateString truncates s to at most width terminal cells, ending it with
// "…" when it is cut. It measures with x/ansi, as lipgloss does, so emoji and
// other wide graphemes are counted the same way the layout counts them.
func TruncateString(s string, width int) string {
	return ansi.Truncate(s, max(width, 0), "…")
}

// TruncateWidth truncates s to at most width terminal cells without a tail.
func TruncateWidth(s string, width int) string {
	return ansi.Truncate(s, max(width, 0), "")
}

// RepoURL returns the URL of the repository.
func RepoURL(publicURL, name string) string {
	name = proto.SanitizeRepo(name) + ".git"
	u, err := url.Parse(publicURL)
	if err == nil && u.Scheme == "ssh" {
		host := u.Hostname()
		port := u.Port()
		var user string
		if u.User != nil {
			user = u.User.Username()
		}
		if port == "" || port == "22" {
			if user == "" {
				user = "git"
			}
			// An IPv6 address needs brackets so its colons are not read
			// as the host and path separator of the scp-like syntax.
			if strings.Contains(host, ":") {
				host = "[" + host + "]"
			}
			return fmt.Sprintf("%s@%s:%s", user, host, name)
		}
		if user != "" {
			user += "@"
		}
		return fmt.Sprintf("ssh://%s%s/%s", user, net.JoinHostPort(host, port), name)
	}

	return fmt.Sprintf("%s/%s", publicURL, name)
}

// VisibilityMarker returns the marker shown after a repository's name: a
// lock for a private repository and a globe for a public one. Both are
// shown so a public repository cannot be mistaken for a private one.
func VisibilityMarker(private bool) string {
	if private {
		return "🔒"
	}
	return "🌐"
}

// IsLayoutNeutralMsg reports whether msg can never change the size a screen
// gives its parts: a spinner tick or a mouse move or wheel turn only redraws.
// Sizing the footer and every page costs a render of the help and the
// repository header, so the screens skip it for these messages.
func IsLayoutNeutralMsg(msg tea.Msg) bool {
	switch msg.(type) {
	case spinner.TickMsg, tea.MouseMotionMsg, tea.MouseWheelMsg:
		return true
	}
	return false
}

// IsInputMsg reports whether msg is user input: a key, mouse or paste event.
func IsInputMsg(msg tea.Msg) bool {
	switch msg.(type) {
	case tea.KeyMsg, tea.MouseMsg, tea.PasteMsg, tea.PasteStartMsg, tea.PasteEndMsg:
		return true
	}
	return false
}
