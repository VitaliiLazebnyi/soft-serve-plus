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
//
// Only these transfer services take a place. The short commands that run git
// to read a repository (repo info, tree, blob, commit, branch and tag) do
// not, so a limit filled by long fetches never refuses or starves them; each
// is one process that ends with its session or git-module's one-minute
// timeout, and the sessions per connection and the connection limits bound
// how many run at once. git-lfs-transfer and git-lfs-authenticate run no git
// process.
//
// A quarter of each limit is kept for sessions of an account or an admin:
// anonymous sessions, which need no registered key, may fill the rest and no
// more, so they cannot lock the accounts out of the server or of their own
// address. Sessions from loopback only count towards the total, as for HTTP
// and the git daemon: a proxy on the same host connects from there and
// every client behind it would share one address's share.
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
// session or its address carries no IP (such as a pipe in tests), or a
// loopback one; such a session only counts towards the total.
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
	if ip.Unmap().IsLoopback() {
		return netip.Prefix{}, false
	}
	return clientaddr.Prefix(ip)
}

// anonymousCap is how many of limit places a session without an account may
// take: all but a quarter, which stay for accounts. A limit of 0 is none.
func anonymousCap(limit int) int {
	return limit - limit/4
}

// acquire reserves a place for a git process for the session of ctx. It
// returns a release function, or errTooManyGitProcesses when a limit is
// reached. An anonymous session reaches it earlier; see gitLimiter.
func (l *gitLimiter) acquire(ctx context.Context, anonymous bool) (func(), error) {
	key, hasKey := gitClientKey(ctx)
	l.mu.Lock()
	defer l.mu.Unlock()
	maxTotal, maxPerIP := l.max, l.maxPerIP
	if anonymous {
		maxTotal, maxPerIP = anonymousCap(maxTotal), anonymousCap(maxPerIP)
	}
	if l.max > 0 && l.total >= maxTotal {
		return nil, errTooManyGitProcesses
	}
	if hasKey && l.maxPerIP > 0 && l.perIP[key] >= maxPerIP {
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
