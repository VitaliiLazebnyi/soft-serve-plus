// Package jobs holds the server's scheduled jobs: syncing pull mirrors and
// sweeping stale LFS temporary files.
package jobs

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"charm.land/log/v2"
	"github.com/charmbracelet/soft-serve/git"
	"github.com/charmbracelet/soft-serve/internal/safego"
	"github.com/charmbracelet/soft-serve/pkg/backend"
	"github.com/charmbracelet/soft-serve/pkg/config"
	"github.com/charmbracelet/soft-serve/pkg/lfs"
	"github.com/charmbracelet/soft-serve/pkg/proto"
	"github.com/charmbracelet/soft-serve/pkg/ssrf"
	"github.com/charmbracelet/soft-serve/pkg/storage"
	"golang.org/x/sync/errgroup"
)

// mirrorRemotes are the remotes of a mirror that passed validation: their
// names, which are what the sync fetches, and their validated urls, which
// render the environment the sync must run with.
type mirrorRemotes struct {
	names     []string
	validated []ssrf.ValidatedGitRemote
}

// validateMirrorRemotes validates every remote configured on a mirror
// repository against address ranges and the operator's ssh host policy, and
// returns them so the caller can fetch exactly those remotes, with the git
// environment their validation requires.
//
// Every remote has to pass, and any failure to read or validate skips the
// sync: a remote that cannot be checked is not one to fetch from.
//
// The remotes and their URLs come from git itself rather than from parsing
// the config: only git knows which of several `url` entries it fetches from,
// how `url.<base>.insteadOf` rewrites them, and which spellings of a remote
// section it accepts. Every URL of a remote is checked, not only the one
// fetched from.
//
// Only fetching each remote by name keeps git to the remotes checked here.
// Without a name git picks for itself: `git fetch` takes the url-or-name in
// `branch.<HEAD>.remote`, and `git remote update` follows the
// `remotes.default` group, either of which can lead to a url or a legacy
// `branches/` or `remotes/` file remote that `git remote` does not list. A
// remote group named like a remote also takes the place of that remote when
// it is fetched by name, so a repository with any remote group is refused,
// and so is one with more than one remote (see errMultipleRemotes).
func validateMirrorRemotes(ctx context.Context, r *git.Repository, policy ssrf.GitRemotePolicy) (mirrorRemotes, error) {
	// The same isolation as the fetch's (see backend.IsolatedGitEnv): the
	// URLs checked here must be the ones the fetch uses, so the account's
	// own url.*.insteadOf must not rewrite them for one and not the other.
	isolated, cleanup, err := backend.IsolatedGitEnv()
	if err != nil {
		return mirrorRemotes{}, err
	}
	defer cleanup()

	keys, err := git.NewCommand(ctx, "config", "--list", "--name-only").AddEnvs(isolated...).RunInDir(r.Path)
	if err != nil {
		return mirrorRemotes{}, fmt.Errorf("reading config: %w", err)
	}
	for _, key := range strings.Split(string(keys), "\n") {
		if strings.HasPrefix(key, "remotes.") {
			return mirrorRemotes{}, fmt.Errorf("remote group %q: %w", strings.TrimPrefix(key, "remotes."), errRemoteGroup)
		}
	}

	out, err := git.NewCommand(ctx, "remote").AddEnvs(isolated...).RunInDir(r.Path)
	if err != nil {
		return mirrorRemotes{}, fmt.Errorf("listing remotes: %w", err)
	}

	names := strings.Fields(string(out))
	if len(names) > 1 {
		return mirrorRemotes{}, fmt.Errorf("remotes %s: %w", strings.Join(names, ", "), errMultipleRemotes)
	}

	var remotes mirrorRemotes
	for _, name := range names {
		// A remote without a url is printed as its own name, which git
		// would fetch from as a local path. That fails validation, as it
		// should.
		out, err := git.NewCommand(ctx, "remote", "get-url", "--all", "--", name).AddEnvs(isolated...).RunInDir(r.Path)
		if err != nil {
			return mirrorRemotes{}, fmt.Errorf("remote %q: reading url: %w", name, err)
		}

		for _, url := range strings.Split(strings.TrimSuffix(string(out), "\n"), "\n") {
			v, err := ssrf.ValidateGitRemote(ctx, url, policy)
			if err != nil {
				return mirrorRemotes{}, fmt.Errorf("remote %q: %w", name, err)
			}
			// fetch and remote update reach each remote by name, so a
			// remote.<name>.proxy must be cleared too.
			remotes.validated = append(remotes.validated, v.Named(name))
		}
		remotes.names = append(remotes.names, name)
	}

	if len(remotes.validated) == 0 {
		return mirrorRemotes{}, fmt.Errorf("no remote url configured")
	}

	return remotes, nil
}

// errRemoteGroup refuses a mirror with a remote group: a group named like a
// remote is fetched in its place, and its members need not be remotes that
// `git remote` lists.
var errRemoteGroup = errors.New("remote groups are not supported on mirrors")

// errMultipleRemotes refuses a mirror with more than one remote: each is
// fetched with --prune and mirrorRefspec, so each would delete the refs the
// others fetched and overwrite those they share.
var errMultipleRemotes = errors.New("a mirror can have only one remote")

// mirrorRefspec is the refspec every mirror fetch uses, the one git clone
// --mirror writes: every ref of the remote, forced, under its own name. The
// job passes it rather than rely on the repository's config, as a repository
// imported without --mirror and turned into a mirror later has no fetch
// refspec, and fetching it would move no branch at all.
const mirrorRefspec = "+refs/*:refs/*"

// syncMirror fetches each named remote of the mirror at path with
// mirrorRefspec, pruning refs the remote no longer has. Naming every remote
// keeps git from choosing one that was not validated. A remote that fails to
// fetch does not stop the others; their errors are joined. Once ctx is done
// no further fetch starts, and one already running is stopped; see
// MirrorPull.runGit.
func (m *MirrorPull) syncMirror(ctx context.Context, path string, names []string, env []string) error {
	var errs []error
	for _, name := range names {
		if ctx.Err() != nil {
			break
		}
		// fetch.unpackLimit=1 makes git keep every pack it receives, as it
		// otherwise does only from 100 objects on. A smaller fetch is
		// unpacked into loose objects as it arrives, which the stall
		// watcher does not measure, so a remote trickling a few large
		// blobs would never be held to the minimum rate.
		if err := m.runGit(ctx, path, env, "-c", "fetch.unpackLimit=1", "fetch", "--prune", "--progress", "--", name, mirrorRefspec); err != nil {
			errs = append(errs, fmt.Errorf("fetching remote %q: %w", name, err))
		}
	}
	if len(errs) == 0 && len(names) > 0 && ctx.Err() == nil {
		m.followRemoteHead(ctx, path, names[0], env)
	}
	return errors.Join(errs...)
}

// followRemoteHead points the mirror's HEAD at the branch the remote's HEAD
// names. The fetch brings every branch over, but HEAD is not a ref it
// carries, so without this a mirror keeps the default branch it was
// imported with: when the upstream renames master to main, HEAD dangles and
// the mirror shows no default branch to clone or browse.
//
// Only the first remote is asked, as the default branch of a mirror with
// several is not defined by any one of them. A remote that does not report
// a branch (a detached HEAD, an empty repository), or one that fails to
// answer, leaves HEAD as it is: the branches are already synced, so this is
// logged and not made a failed sync.
func (m *MirrorPull) followRemoteHead(ctx context.Context, path, remote string, env []string) {
	if m.remoteHead == nil {
		return
	}
	ref, err := m.remoteHead(ctx, path, env, remote)
	if err != nil {
		if ctx.Err() == nil {
			m.logger.Warn("could not read the default branch of the remote", "remote", remote, "err", err, "path", path)
		}
		return
	}
	if ref == "" {
		return
	}
	if err := m.runGit(ctx, path, env, "symbolic-ref", "HEAD", ref); err != nil && ctx.Err() == nil {
		m.logger.Warn("could not point HEAD at the default branch of the remote", "remote", remote, "ref", ref, "err", err, "path", path)
	}
}

// remoteHead is the default MirrorPull.remoteHead.
func remoteHead(ctx context.Context, dir string, env []string, remote string) (string, error) {
	out, err := backend.RunRemoteGitOutput(ctx, dir, env, "ls-remote", "--symref", "--", remote, "HEAD")
	if err != nil {
		return "", err
	}
	return parseRemoteHead(out), nil
}

// parseRemoteHead returns the branch, as refs/heads/..., that the output of
// git ls-remote --symref HEAD says HEAD points at, or "" when it says none.
func parseRemoteHead(out string) string {
	for line := range strings.SplitSeq(out, "\n") {
		rest, ok := strings.CutPrefix(line, "ref: ")
		if !ok {
			continue
		}
		ref, name, _ := strings.Cut(rest, "\t")
		if name == "HEAD" && strings.HasPrefix(ref, "refs/heads/") {
			return ref
		}
	}
	return ""
}

// MirrorPull is the mirror-pull job: it fetches every pull mirror from its
// remotes, and their LFS objects when LFS is enabled. Make one with
// NewMirrorPull.
type MirrorPull struct {
	cfg    *config.Config
	be     *backend.Backend
	logger *log.Logger

	// timeout bounds the whole sync of one mirror, its fetches and its
	// LFS objects.
	//
	// Stalls are caught much sooner by the low-speed and keepalive
	// settings in RemoteGitEnv and by the LFS client's stall timeout;
	// this is the backstop for what those miss, such as git:// remotes,
	// which git dials itself with no read timeout, and remotes or LFS
	// endpoints that trickle data just fast enough.
	timeout time.Duration

	// stallTimeout bounds how long the fetch of a mirror may go without
	// a sign of life, and how long a transfer may crawl. git offers no
	// read timeout for git:// remotes, and the low-speed settings do not
	// stop an http remote that trickles just above the limit, so this
	// watches the progress itself (see stallWatcher): git printing
	// progress, or the pack it is receiving growing, keeps the worker up
	// to timeout; neither for stallTimeout, or a transfer that grows
	// every sample but slower than ssrf.GitLowSpeedLimit a second, stops
	// it instead of holding the worker for the whole of timeout. The
	// download of the LFS objects is held to the same rate.
	stallTimeout time.Duration

	// workers is how many mirrors sync at once; 0, the default, means
	// GOMAXPROCS as it is when the job runs, which follows the CPU limit
	// of the server's cgroup.
	workers int

	// runGit runs one git command of a mirror sync in dir with env
	// applied: backend.RunRemoteGit, which an import's clone runs through
	// too. It stops git with SIGTERM once ctx is done, at shutdown or
	// when the sync runs out of time, and caps the output it keeps.
	runGit func(ctx context.Context, dir string, env []string, args ...string) error

	// remoteHead returns the branch the remote's HEAD points at, as
	// refs/heads/..., or "" when it points at none. nil leaves HEAD alone.
	// It runs ls-remote through backend.RunRemoteGitOutput, so it has the
	// isolated environment and the pinned address of a fetch.
	remoteHead func(ctx context.Context, dir string, env []string, remote string) (string, error)

	// syncLFS stores the LFS objects a mirror sync fetched pointers to:
	// Backend.SyncRepoLFSObjects.
	syncLFS func(ctx context.Context, repo proto.Repository, client backend.LFSClient) error

	// recordSync records the outcome of a sync: Backend.RecordMirrorSync.
	recordSync func(ctx context.Context, repo proto.Repository, syncErr error) error

	// recordTimeout bounds recording one outcome. The record is made
	// outside the sync's deadline and survives shutdown, so without a
	// bound of its own a hung database would pin the worker and keep
	// Cron.Shutdown waiting for it.
	recordTimeout time.Duration

	// slowMu guards slow, the IDs of the mirrors whose last sync ran out
	// of time. Run starts them after the others, so the few mirrors that
	// stall for the whole timeout do not take workers from the many that
	// are quick while they wait.
	slowMu sync.Mutex
	slow   map[int64]struct{}
}

// mirrorRecordTimeout is the default MirrorPull.recordTimeout.
const mirrorRecordTimeout = 30 * time.Second

// mirrorSyncTimeout is the default MirrorPull.timeout.
const mirrorSyncTimeout = time.Hour

// mirrorStallTimeout is the default MirrorPull.stallTimeout.
const mirrorStallTimeout = 5 * time.Minute

// NewMirrorPull returns the mirror-pull job of the server with cfg and be,
// logging to logger, or log.Default() when it is nil. A nil cfg or be is an
// error.
func NewMirrorPull(cfg *config.Config, be *backend.Backend, logger *log.Logger) (*MirrorPull, error) {
	if cfg == nil {
		return nil, config.ErrNilConfig
	}
	if be == nil {
		return nil, errNilBackend
	}
	if logger == nil {
		logger = log.Default()
	}
	maxSize := cfg.MaxPushSize
	return &MirrorPull{
		cfg:          cfg,
		be:           be,
		logger:       logger.WithPrefix("jobs.mirror"),
		timeout:      mirrorSyncTimeout,
		stallTimeout: mirrorStallTimeout,
		// A remote can grow without bound, so a fetch is stopped once the
		// mirror outgrows what a push may have.
		runGit: func(ctx context.Context, dir string, env []string, args ...string) error {
			return backend.RunRemoteGitLimited(ctx, dir, env, dir, maxSize, args...)
		},
		remoteHead: remoteHead,
		syncLFS:    be.SyncRepoLFSObjects,

		recordSync:    be.RecordMirrorSync,
		recordTimeout: mirrorRecordTimeout,
	}, nil
}

// errNilBackend is returned by NewMirrorPull for a nil backend.
var errNilBackend = errors.New("jobs: nil backend")

// Run fetches every pull mirror from its remotes, and their LFS objects when
// LFS is enabled, and records the outcome of each sync (see
// Backend.RecordMirrorSync). Up to GOMAXPROCS mirrors sync at once; it
// returns when all of them are done. Once ctx is done no further mirror
// starts; see syncMirror for what happens to one already running. A mirror
// whose sync panics is logged and does not stop the others.
func (m *MirrorPull) Run(ctx context.Context) {
	logger, b := m.logger, m.be

	// The same guards that protect imports protect syncs, and the same
	// too-old git ignores them.
	if reason := b.ImportsDisabledReason(ctx); reason != "" {
		logger.Warn("skipping mirror sync", "reason", reason)
		return
	}

	repos, err := b.Repositories(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		logger.Error("error getting repositories", "err", err)
		return
	}

	var mirrors []proto.Repository
	for _, repo := range repos {
		if repo.IsMirror() {
			mirrors = append(mirrors, repo)
		}
	}
	m.deprioritiseSlow(mirrors)

	logger.Debug("updating mirror repos")
	var g errgroup.Group
	g.SetLimit(m.workerLimit())
	for _, repo := range mirrors {
		// Go waits for a free slot, so the server may have begun to stop
		// in the meantime.
		if ctx.Err() != nil {
			break
		}
		g.Go(func() error {
			m.syncMirrorWorker(ctx, repo)
			return nil
		})
	}
	_ = g.Wait()
}

// deprioritiseSlow moves the mirrors whose last sync ran out of time behind
// the others, keeping the order within each group.
func (m *MirrorPull) deprioritiseSlow(mirrors []proto.Repository) {
	m.slowMu.Lock()
	defer m.slowMu.Unlock()
	if len(m.slow) == 0 {
		return
	}
	isSlow := func(r proto.Repository) bool {
		_, ok := m.slow[r.ID()]
		return ok
	}
	slices.SortStableFunc(mirrors, func(a, b proto.Repository) int {
		switch sa, sb := isSlow(a), isSlow(b); {
		case sa == sb:
			return 0
		case sa:
			return 1
		default:
			return -1
		}
	})
}

// noteSyncTime remembers whether the sync of the mirror id ran out of time,
// for the next run to order by.
func (m *MirrorPull) noteSyncTime(id int64, timedOut bool) {
	m.slowMu.Lock()
	defer m.slowMu.Unlock()
	if !timedOut {
		delete(m.slow, id)
		return
	}
	if m.slow == nil {
		m.slow = map[int64]struct{}{}
	}
	m.slow[id] = struct{}{}
}

// workerLimit returns how many mirrors a run syncs at once: workers, or
// GOMAXPROCS when it is 0.
func (m *MirrorPull) workerLimit() int {
	if m.workers > 0 {
		return m.workers
	}
	return max(runtime.GOMAXPROCS(0), 1)
}

// syncMirrorWorker syncs the mirror repo in a worker of Run and records the
// outcome on its row. A panic is logged with the repository's name.
func (m *MirrorPull) syncMirrorWorker(ctx context.Context, repo proto.Repository) {
	logger := m.logger
	name := repo.Name()
	// The worker's slot may have come free only after the server began
	// to stop.
	if ctx.Err() != nil {
		return
	}
	var err error
	if perr := safego.Run(logger.With("repo", name), func() { err = m.syncMirrorRepo(ctx, repo) }); perr != nil {
		err = perr
	}
	// A sync the server stopped did not fail, and one of a repository
	// that is no longer a mirror, or that is no longer the one listed,
	// did not happen.
	if errors.Is(err, errNotMirror) || errors.Is(err, errReplaced) || ctx.Err() != nil {
		return
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), m.recordTimeout)
	defer cancel()
	if rerr := m.recordSync(rctx, repo, err); rerr != nil {
		logger.Warn("failed to record the mirror sync", "repo", name, "err", rerr)
	}
}

// outOfTime reports whether a mirror sync that ended with err, under ctx,
// its deadline, inside jobCtx, the job's, was stopped by its deadline: it
// failed, ctx's deadline passed, and the server is not stopping. A sync that
// succeeded just as the deadline passed did not run out of time.
func outOfTime(ctx, jobCtx context.Context, err error) bool {
	return err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) && jobCtx.Err() == nil
}

// errNotMirror is returned by syncMirrorRepo for a repository that is no
// longer a mirror.
var errNotMirror = errors.New("not a mirror")

// errReplaced is returned by syncMirrorRepo when the name of the listed
// repository is gone or belongs to another repository now: the listed one
// was renamed, deleted, or deleted and created again. The next run lists
// what is there then.
var errReplaced = errors.New("repository replaced")

// syncMirrorRepo syncs the pull mirror listed, the repository the job
// listed: its remotes, then its LFS objects. It acts only on the repository
// with listed's ID, and does nothing for a name that is not that
// repository's any more. It logs what went wrong, and returns it so the job can record it: nil
// once every step succeeded or had nothing to do.
func (m *MirrorPull) syncMirrorRepo(jobCtx context.Context, listed proto.Repository) (err error) {
	cfg, logger, b := m.cfg, m.logger, m.be
	name := listed.Name()
	// One deadline for the whole sync: the job waits for every mirror, and
	// cron skips its runs while one is still going, so a mirror whose
	// remote or LFS endpoint keeps a transfer going for ever would stop
	// every mirror from syncing. The steps below stop quietly once ctx is
	// done, as at shutdown, so running out of time is logged here.
	ctx, cancel := context.WithTimeout(jobCtx, m.timeout)
	defer cancel()
	defer func() {
		if errors.Is(err, errFetchStalled) {
			m.noteSyncTime(listed.ID(), true)
			logger.Warn("mirror sync stopped, it made no progress", "repo", name, "stall_timeout", m.stallTimeout)
		} else if outOfTime(ctx, jobCtx, err) {
			m.noteSyncTime(listed.ID(), true)
			logger.Warn("mirror sync stopped, it ran out of time", "repo", name, "timeout", m.timeout)
			err = fmt.Errorf("the sync ran out of time after %v", m.timeout)
		} else if err == nil {
			m.noteSyncTime(listed.ID(), false)
		}
	}()

	// The job lists the repositories once and works through them for as
	// long as the slowest takes, so the mirror flag is read again here.
	// Fetching with --prune a repository switched off since would delete
	// every branch pushed to it after the switch.
	repo, err := b.Repository(ctx, name)
	if errors.Is(err, proto.ErrRepoNotFound) {
		logger.Debug("skipping repository that is gone or renamed", "repo", name)
		return errReplaced
	}
	if err != nil {
		logger.Error("error reading repository", "repo", name, "err", err)
		return err
	}
	if repo.ID() != listed.ID() {
		logger.Debug("skipping repository replaced since the job listed it", "repo", name)
		return errReplaced
	}
	if !repo.IsMirror() {
		logger.Debug("skipping repository that is no longer a mirror", "repo", name)
		return errNotMirror
	}
	r, err := repo.Open(ctx)
	if err != nil {
		logger.Error("error opening repository", "repo", name, "err", err)
		return err
	}

	// Re-validate every configured remote before syncing. The sync fetches
	// all of them, and a remote may predate the import-time guard or have
	// been written out of band. Validation failure skips the repo entirely.
	// No user acts here, so the owner stands in for the importer. An owner
	// that cannot be looked up gets the policy of nobody, which refuses ssh
	// without an allowlist.
	owner, err := b.UserByID(ctx, repo.UserID())
	if err != nil {
		logger.Warn("mirror owner not found, treating as unprivileged", "repo", name, "err", err)
		owner = nil
	}
	policy := backend.RemotePolicy(cfg, owner)

	remotes, err := validateMirrorRemotes(ctx, r, policy)
	if err != nil {
		logger.Warn("skipping mirror sync, remote failed validation", "repo", name, "err", err)
		return err
	}

	// When a fetch fails the LFS sync is skipped too; the next run tries
	// both again.
	syncEnv := backend.RemoteGitEnv(cfg, remotes.validated...)
	if err := m.fetchMirror(ctx, name, r.Path, remotes.names, syncEnv); err != nil {
		return err
	}

	if !cfg.LFS.Enabled {
		return nil
	}
	lfsEndpoint, _, err := r.ConfigGet("lfs.url")
	if err != nil {
		logger.Error("error getting git config", "repo", name, "err", err)
		return err
	}
	if lfsEndpoint == "" {
		// If there is no LFS url defined, means the repo doesn't use LFS
		// and we can skip it.
		return nil
	}

	// The endpoint is stored in the repo config and may predate
	// validation, so check it before dialing.
	v, err := ssrf.ValidateGitRemote(ctx, lfsEndpoint, policy)
	if err != nil {
		logger.Warn("skipping lfs sync, endpoint failed validation", "repo", name, "err", err)
		return fmt.Errorf("lfs endpoint: %w", err)
	}
	// An ssh or scp-style endpoint, which older imports stored, is
	// refused: objects are fetched over http(s) only.
	if v.Transport == ssrf.GitTransportSSH {
		logger.Warn("skipping lfs sync", "repo", name, "err", lfs.ErrUnsupportedEndpoint)
		return nil
	}

	ep, err := lfs.NewEndpoint(lfsEndpoint)
	if err != nil {
		logger.Warn("skipping lfs sync", "repo", name, "err", err)
		return err
	}

	lfsDir := storage.RepoDir(cfg.DataPath, repo.ID())
	err = m.watched(ctx, "lfs sync", false, func() int64 { return dirSize(lfsDir) }, func(ctx context.Context) error {
		return m.syncLFS(ctx, repo, lfs.NewClient(ep, logger))
	})
	if err != nil {
		switch {
		case errors.Is(err, errFetchStalled):
			// Logged where the sync is recorded.
		case errors.Is(err, backend.ErrLFSObjectsUnavailable):
			// The next sync tries them again.
			logger.Warn("mirrored repository without some lfs objects", "repo", name, "err", err)
		case ctx.Err() != nil:
			// The server is stopping, or the sync ran out of time.
		default:
			logger.Error("failed to store missing lfs objects", "err", err, "path", r.Path)
		}
		return err
	}
	return nil
}

// fetchMirror fetches the named remotes of the mirror in dir. It returns nil
// when the sync should go on to the lfs objects, and otherwise the error,
// after logging a failed fetch, so the lfs sync is skipped until the next
// run. Once ctx is done it starts no further fetch and returns ctx's error
// without logging: the server is stopping, or the sync ran out of time.
func (m *MirrorPull) fetchMirror(ctx context.Context, name, dir string, remotes []string, env []string) error {
	err := m.watched(ctx, "fetch", true, func() int64 { return tempPackSize(dir) }, func(ctx context.Context) error {
		return m.syncMirror(ctx, dir, remotes, env)
	})
	if err != nil && !errors.Is(err, errFetchStalled) && ctx.Err() == nil {
		m.logger.Error("error syncing mirror", "repo", name, "err", err)
	}
	return err
}

// watched runs run under a stallWatcher and returns what it returned. When
// the watcher stopped it, the error is errFetchStalled; when ctx is done,
// ctx's error, whatever run made of it. phase names the step in the error.
// size measures what the step has written so far. silent says whether a
// step that prints and writes nothing is stalled (the fetch), or may just be
// busy (the scan of the history before the LFS downloads, which the client's
// own timeout covers once it is on the wire).
func (m *MirrorPull) watched(ctx context.Context, phase string, silent bool, size func() int64, run func(context.Context) error) error {
	if m.stallTimeout <= 0 {
		err := run(ctx)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return err
	}
	fctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	w := &stallWatcher{stall: m.stallTimeout, minRate: ssrf.GitLowSpeedLimit, size: size, silent: silent}
	w.note()
	go w.watch(fctx, func(why string) { cancel(&stallError{why: why}) })

	err := run(backend.WithRemoteGitActivity(fctx, w.note))
	var se *stallError
	if errors.As(context.Cause(fctx), &se) && ctx.Err() == nil {
		return fmt.Errorf("the %s made no progress: %s: %w", phase, se.why, errFetchStalled)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	return err
}

// errFetchStalled is the error of a fetch, or an LFS sync, stopped for making
// no progress.
var errFetchStalled = errors.New("fetch stalled")

// stallError is the cause a stallWatcher stops a step with.
type stallError struct{ why string }

func (e *stallError) Error() string { return e.why }

// stallWatcher stops a transfer that is stuck or crawling. What it watches
// is what is reliable for real git rather than any change on disk: git
// writes nothing to the repository while the remote counts and compresses
// objects, nor while it resolves deltas or checks connectivity, but it
// prints progress (note) through all of them. So the transfer is alive as
// long as git prints something or the files it receives into grow, and when
// silent is set it is stalled once neither has happened for stall.
//
// Life is not enough: a remote that sends a byte now and then keeps the
// files growing for ever. So a transfer that has grown at all over the last
// stall must have averaged minRate bytes a second over it, or it is stalled
// too. size is only a sum of a few files (not a walk of the
// repository), since it is called every stall/5 for each fetching mirror.
type stallWatcher struct {
	stall   time.Duration
	minRate int64
	size    func() int64
	silent  bool

	lastOutput atomic.Int64 // unix nanoseconds of the last sign of life
}

// note records a sign of life.
func (w *stallWatcher) note() { w.lastOutput.Store(time.Now().UnixNano()) }

// watch calls stalled with the reason once the transfer is stalled, and
// returns when ctx is done or it has done so.
func (w *stallWatcher) watch(ctx context.Context, stalled func(why string)) {
	t := time.NewTicker(max(w.stall/5, time.Millisecond))
	defer t.Stop()
	type sample struct {
		at   time.Time
		size int64
	}
	last := w.size()
	alive := time.Now()
	window := []sample{{alive, last}} // the samples of the last stall, plus the one before them
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			size := w.size()
			if size > last {
				alive = now
			}
			last = size
			if out := time.Unix(0, w.lastOutput.Load()); out.After(alive) {
				alive = out
			}
			window = append(window, sample{now, size})
			for len(window) > 2 && now.Sub(window[1].at) >= w.stall {
				window = window[1:]
			}
			// The rate is taken over the whole window rather than over an
			// unbroken run of growth, so a remote that sends a byte every
			// second or third sample is held to it too.
			if old := window[0]; now.Sub(old.at) >= w.stall && size > old.size {
				span := now.Sub(old.at)
				if float64(size-old.size) < float64(w.minRate)*span.Seconds() {
					stalled(fmt.Sprintf("it received %d bytes in %v, below %d a second", size-old.size, span.Round(time.Millisecond), w.minRate))
					return
				}
			}
			if w.silent && now.Sub(alive) >= w.stall {
				stalled(fmt.Sprintf("nothing was printed or written for %v", w.stall))
				return
			}
		}
	}
}

// tempPackSize returns the size of the temporary pack files git is receiving
// into in the repository at dir, which grow as the remote sends.
func tempPackSize(dir string) int64 {
	pack := filepath.Join(dir, "objects", "pack")
	entries, _ := os.ReadDir(pack)
	var size int64
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), "tmp_") || e.IsDir() {
			continue
		}
		size += openFileSize(filepath.Join(pack, e.Name()))
	}
	return size
}

// openFileSize returns the size of the file at path, read through a handle
// to it. On Windows the size in a directory listing, and in a stat by path,
// is not brought up to date while another process still has the file open
// for writing, so a pack git is receiving would look as if it never grew.
// A file that cannot be opened, as one git just renamed, counts as empty.
func openFileSize(path string) int64 {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close() //nolint:errcheck // read-only
	info, err := f.Stat()
	if err != nil {
		return 0
	}
	return info.Size()
}

// dirSize returns the size of the files under dir; what can't be read, or
// vanishes while it is walked, counts for nothing.
func dirSize(dir string) int64 {
	var size int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			size += info.Size()
		}
		return nil
	})
	return size
}
