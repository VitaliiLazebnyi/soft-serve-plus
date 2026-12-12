package cmd

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"

	"github.com/charmbracelet/soft-serve/internal/clientaddr"
)

// errTooManyGitProcesses is what a git service over SSH is refused with
// while the server already runs as many as ssh.max_git_processes or
// ssh.max_git_processes_per_ip allow. It is a plain message for the client:
// the retry is theirs to make.
var errTooManyGitProcesses = errors.New("too many git operations running, try again later")

// gitLimiter caps the git service processes (upload-pack, upload-archive and
// receive-pack) running for SSH sessions at once, in total and per client
// address. The connection limits and the sessions allowed per connection
// multiply: 256 connections of 10 sessions each could otherwise run
// thousands of pack builds, each a process of its own. A zero limit turns
// that check off.
type gitLimiter struct {
	max      int
	maxPerIP int

	mu    sync.Mutex
	total int
	perIP map[netip.Prefix]int
}

func newGitLimiter(maxTotal, maxPerIP int) *gitLimiter {
	return &gitLimiter{
		max:      maxTotal,
		maxPerIP: maxPerIP,
		perIP:    make(map[netip.Prefix]int),
	}
}

// gitClientKey returns the key the client of the session ctx belongs to is
// counted under; see clientaddr.Prefix. ok is false when the context has no
// session or its address carries no IP, such as a pipe in tests; such a
// session only counts towards the total.
func gitClientKey(ctx context.Context) (netip.Prefix, bool) {
	s := SessionFromContext(ctx)
	if s == nil {
		return netip.Prefix{}, false
	}
	addr := s.RemoteAddr()
	var ip netip.Addr
	switch a := addr.(type) {
	case nil:
		return netip.Prefix{}, false
	case *net.TCPAddr:
		ip, _ = netip.AddrFromSlice(a.IP)
	default:
		ap, err := netip.ParseAddrPort(addr.String())
		if err != nil {
			return netip.Prefix{}, false
		}
		ip = ap.Addr()
	}
	return clientaddr.Prefix(ip)
}

// acquire reserves a place for a git process for the session of ctx. It
// returns a release function, or errTooManyGitProcesses when a limit is
// reached.
func (l *gitLimiter) acquire(ctx context.Context) (func(), error) {
	key, hasKey := gitClientKey(ctx)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.max > 0 && l.total >= l.max {
		return nil, errTooManyGitProcesses
	}
	if hasKey && l.maxPerIP > 0 && l.perIP[key] >= l.maxPerIP {
		return nil, errTooManyGitProcesses
	}
	l.total++
	if hasKey {
		l.perIP[key]++
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			defer l.mu.Unlock()
			l.total--
			if hasKey {
				if l.perIP[key] <= 1 {
					delete(l.perIP, key)
				} else {
					l.perIP[key]--
				}
			}
		})
	}, nil
}
