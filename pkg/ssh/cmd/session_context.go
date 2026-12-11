package cmd

import (
	"context"

	"charm.land/ssh"
)

// ContextKeySession is the context key for the SSH session.
var ContextKeySession = &struct{ string }{"session"}

// SessionFromContext returns the SSH session from the context.
func SessionFromContext(ctx context.Context) ssh.Session {
	if s, ok := ctx.Value(ContextKeySession).(ssh.Session); ok {
		return s
	}
	return nil
}

// hasPty reports whether the session has a pseudo-terminal, which is when
// output is read on a terminal rather than piped to a file or a command.
func hasPty(ctx context.Context) bool {
	s := SessionFromContext(ctx)
	if s == nil {
		return false
	}
	_, _, isPty := s.Pty()
	return isPty
}
