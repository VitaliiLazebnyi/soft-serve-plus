// Package backend is the server's business logic. The SSH, HTTP and git
// daemon transports, the TUI and the jobs call it to read and change
// repositories, users, collaborators, settings, access tokens, LFS objects
// and webhooks; it decides who may do what and keeps the database and the
// repository directories in step.
package backend

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"charm.land/log/v2"
	"github.com/charmbracelet/soft-serve/git"
	"github.com/charmbracelet/soft-serve/pkg/config"
	"github.com/charmbracelet/soft-serve/pkg/db"
	"github.com/charmbracelet/soft-serve/pkg/lfs"
	"github.com/charmbracelet/soft-serve/pkg/ssrf"
	"github.com/charmbracelet/soft-serve/pkg/store"
	"github.com/charmbracelet/soft-serve/pkg/webhook"
)

// Backend is the Soft Serve backend that handles users, repositories, and
// server settings management and operations.
type Backend struct {
	cfg    *config.Config
	db     *db.DB
	store  store.Store
	logger *log.Logger

	// importsMu guards importsChecked and importsReason, the answer of the
	// import gate (see ImportsDisabledReason) once a check of git's version
	// has given one.
	importsMu      sync.Mutex
	importsChecked bool
	importsReason  string

	// deliveries runs the webhook deliveries in the background, bounded, and
	// tracks them so shutdown can wait for them.
	deliveries *deliveryQueue

	// abandoned is set when shutdown stops waiting for the queued
	// deliveries. A job that starts after that records its events as
	// undelivered instead of sending them (see WaitForDeliveries).
	abandoned atomic.Bool

	// recorder records, in the background, the events dropped because the
	// delivery queue was full, so a push does not wait for the writes.
	recorder *recorder

	// afterPushes counts the AfterPush calls in flight, so shutdown can wait
	// for them before it closes the delivery queue and the database.
	afterPushes afterPushGate

	// webhooks builds, sends and records the webhook events.
	webhooks *webhook.Sender

	// imports counts the imports in flight and cancels them at shutdown.
	imports *importTracker

	// afterPushStarted, when a test sets it, runs in AfterPush once it is
	// counted as in flight.
	afterPushStarted func()

	// afterRegister, when a test sets it, runs once registerRepository has
	// committed a new repository.
	afterRegister func()

	// pushGates orders pushes against the removal of repositories created
	// by a push; see BeginPush and RemovePushCreatedRepository.
	pushGates pushGates

	// pushCreatedRetry is how RemovePushCreatedRepository retries removing
	// a directory left behind; see removePushCreatedDir.
	pushCreatedRetry retryPolicy

	// renameTxDone, when a test sets it, replaces the result of a rename's
	// transaction, as a COMMIT whose answer was lost would.
	renameTxDone func(error) error

	// registerTxDone and deleteTxDone, when a test sets them, replace the
	// result of a create's or delete's transaction, as a COMMIT whose answer
	// was lost would.
	registerTxDone func(error) error
	deleteTxDone   func(error) error

	// The fields below are set by New and replaced only by tests of this
	// package, each on its own Backend.

	// binVersion returns the installed git's version, for the import gate.
	binVersion func(ctx context.Context) (git.Version, error)
	// validateGitRemote validates an import or mirror remote.
	validateGitRemote func(ctx context.Context, remote string, policy ssrf.GitRemotePolicy) (ssrf.ValidatedGitRemote, error)
	// searchPointerBlobs scans a repository for LFS pointers.
	searchPointerBlobs func(ctx context.Context, r *git.Repository, include, exclude []string, pointerChan chan<- lfs.PointerBlob, errChan chan<- error)
	// accessTimeout bounds each access lookup (see accessLookup); zero
	// means accessLookupTimeout. Tests of this package shorten it.
	accessTimeout time.Duration

	// importTimeout bounds a whole import: the clone, and the LFS fetch
	// when asked for. The low-speed limits in ssrf.GitEnv catch a stalled
	// http remote sooner; this catches one that trickles just fast enough,
	// and the ssh and git transports, which have no such limit.
	importTimeout time.Duration
	// beforePushCreatedDelete, when set, runs in
	// RemovePushCreatedRepository after the check for refs and before the
	// transaction that checks the rest and deletes the repository, with the
	// repository's gate held.
	beforePushCreatedDelete func()
	// afterRefSnapshot, when set, runs in pushCreatedRefSnapshot with the
	// repository's directory rp, right after the snapshot of its refs, so
	// it follows the snapshot wherever RemovePushCreatedRepository takes it.
	afterRefSnapshot func(rp string)
	// afterImportClone, when set, runs in importRepository once the clone
	// succeeded, before ctx is checked.
	afterImportClone func()
}

// noReplaceObjectsEnv is the variable that makes git read objects as they
// are stored, ignoring refs/replace (see New).
const noReplaceObjectsEnv = "GIT_NO_REPLACE_OBJECTS"

// SetWebhookRetryDelays sets the waits before each automatic retry of a failed
// webhook delivery; none turns the retries off. It is for tests, which count
// one attempt per delivery and must not wait for the backoff. Call it before
// the Backend is used.
func (d *Backend) SetWebhookRetryDelays(delays ...time.Duration) {
	d.webhooks.SetRetryDelays(delays...)
}

// New returns a new Soft Serve backend.
//
// New sets GIT_NO_REPLACE_OBJECTS=1 in the environment of the whole
// process, a side effect beyond the backend it returns, so every git
// process the server and its hooks start reads objects as they are stored. A
// refs/replace ref, which anyone who may push can push and a --mirror
// import fetches, would otherwise change what the server shows of a
// repository (trees, blobs, logs, READMEs, webhook payloads), while
// upload-pack ignores it and clones get the original objects.
//
// It logs to logger, the default logger when nil.
func New(cfg *config.Config, dbx *db.DB, st store.Store, logger *log.Logger) *Backend {
	_ = os.Setenv(noReplaceObjectsEnv, "1") // only fails for an invalid name
	if logger == nil {
		logger = log.Default()
	}
	webhooks := webhook.NewSender(cfg, dbx, st, logger)
	logger = logger.WithPrefix("backend")
	searchPointerBlobs := func(ctx context.Context, r *git.Repository, include, exclude []string, pointerChan chan<- lfs.PointerBlob, errChan chan<- error) {
		lfs.SearchPointerBlobsBetween(ctx, logger, r, include, exclude, pointerChan, errChan)
	}
	b := &Backend{
		cfg:    cfg,
		db:     dbx,
		store:  st,
		logger: logger,

		deliveries:       newDeliveryQueue(maxBackgroundDeliveries, maxQueuedDeliveries, logger),
		recorder:         newRecorder(maxPendingRecordings, logger),
		webhooks:         webhooks,
		imports:          newImportTracker(),
		pushCreatedRetry: pushCreatedDirRetry,

		binVersion:         git.BinVersion,
		validateGitRemote:  ssrf.ValidateGitRemote,
		searchPointerBlobs: searchPointerBlobs,
		importTimeout:      time.Hour,
	}
	return b
}

// ImportsDisabledReason returns why repository imports and mirror syncs are
// off, or "" when they are allowed. git's version is checked under ctx, once
// per backend; the server does so at start-up, and logs the reason. A check
// that ctx cut short says nothing about git, so it is not kept and the next
// caller checks again. The reason is for the server log; users get
// proto.ErrImportsDisabled.
func (d *Backend) ImportsDisabledReason(ctx context.Context) string {
	d.importsMu.Lock()
	defer d.importsMu.Unlock()
	if d.importsChecked {
		return d.importsReason
	}
	reason := checkGitVersion(ctx, d.binVersion)
	if reason == "" || ctx.Err() == nil {
		d.importsChecked, d.importsReason = true, reason
	}
	return reason
}

// minImportGitVersion is the oldest git that honours the settings the import
// and mirror guards rely on: http.curloptResolve (2.37) for pinning the
// validated address and http.followRedirects via GIT_CONFIG_* (2.31). Older
// git silently ignores unknown keys, so on 2.31 to 2.36 the pin would be
// dropped and the guard open to DNS rebinding.
var minImportGitVersion = git.Version{Major: 2, Minor: 37}

// checkGitVersion returns why imports must stay off, or "" if the git whose
// version binVersion returns under ctx is new enough. Running a clone under a
// git that ignores the guards would be worse than refusing it, so an
// unreadable version also closes the gate, until the server restarts.
func checkGitVersion(ctx context.Context, binVersion func(ctx context.Context) (git.Version, error)) string {
	v, err := binVersion(ctx)
	if err != nil {
		return fmt.Sprintf("cannot determine git version: %v", err)
	}
	if v.Less(minImportGitVersion) {
		return fmt.Sprintf("git %s is older than %s, which imports and mirror syncs need to be safe", v, minImportGitVersion)
	}
	return ""
}

// accessLookupTimeout bounds the database lookups that decide whether a
// request may be served: the repository and its collaborator row, the
// settings that set the anonymous access, and the user behind a key or
// token. A held row lock or a stuck database then refuses the client
// instead of holding its connection, and one of the server's connection
// slots, until the idle or the maximum timeout. It does not bound the git
// service that follows a lookup: the lookups run under their own derived
// context and the caller's is passed on untouched.
//
// On SQLite the busy timeout of the data source (5 s by default) ends a wait
// for the write lock first, so the limit matters for Postgres, whose lock
// waits have no limit of their own.
const accessLookupTimeout = 10 * time.Second

// ErrAccessTimeout is wrapped by the error of an access lookup that ran
// out of accessLookupTimeout. The transports refuse the client with their
// generic lookup-failure answer, so it does not tell whether the repository
// exists, and the server log names the timeout.
var ErrAccessTimeout = errors.New("access lookup timed out")

// accessLookupLimit is the time one access lookup may take.
func (d *Backend) accessLookupLimit() time.Duration {
	if d.accessTimeout == 0 {
		return accessLookupTimeout
	}
	return d.accessTimeout
}

// accessLookup returns a context for one access lookup under ctx, and a
// function that releases it and maps the lookup's error: one caused by the
// lookup's own deadline, not by ctx ending, wraps ErrAccessTimeout and
// the deadline error.
func (d *Backend) accessLookup(ctx context.Context) (context.Context, func(error) error) {
	limit := d.accessLookupLimit()
	lctx, cancel := context.WithTimeout(ctx, limit)
	return lctx, func(err error) error {
		defer cancel()
		if err != nil && !errors.Is(err, ErrAccessTimeout) && ctx.Err() == nil && errors.Is(lctx.Err(), context.DeadlineExceeded) {
			// The Postgres driver reports a statement the deadline ended
			// as a cancelled query (57014), which does not wrap the
			// deadline error, so it is added here.
			if !errors.Is(err, context.DeadlineExceeded) {
				err = fmt.Errorf("%w: %w", context.DeadlineExceeded, err)
			}
			return fmt.Errorf("%w after %v: %w", ErrAccessTimeout, limit, err)
		}
		return err
	}
}
