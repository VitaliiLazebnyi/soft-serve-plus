// Package sshlfs serves Git LFS over SSH: git-lfs-transfer, the SSH transfer
// protocol, and git-lfs-authenticate, which hands out a token for the HTTP
// API.
package sshlfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"time"

	"charm.land/log/v2"
	"github.com/charmbracelet/git-lfs-transfer/transfer"
	"github.com/charmbracelet/soft-serve/pkg/config"
	"github.com/charmbracelet/soft-serve/pkg/db"
	"github.com/charmbracelet/soft-serve/pkg/db/models"
	"github.com/charmbracelet/soft-serve/pkg/gitserve"
	"github.com/charmbracelet/soft-serve/pkg/lfs"
	"github.com/charmbracelet/soft-serve/pkg/proto"
	"github.com/charmbracelet/soft-serve/pkg/storage"
	"github.com/charmbracelet/soft-serve/pkg/store"
)

// Store is the part of store.Store a transfer uses.
type Store interface {
	store.LFSStore
	store.RepositoryStore
}

// TransferDeps are what Transfer needs of the server.
type TransferDeps struct {
	// Config gives the data path the objects are stored under.
	Config *config.Config
	DB     *db.DB
	Store  Store
	// Logger is the session's logger; nil means log.Default().
	Logger *log.Logger
}

// lfsTransfer implements transfer.Backend.
type lfsTransfer struct {
	// ctx is the session's. transfer.Backend's methods take none, so the
	// backend keeps the one Transfer was called with, for as long as it
	// runs.
	ctx     context.Context
	cfg     *config.Config
	dbx     *db.DB
	store   Store
	logger  *log.Logger
	storage storage.Storage
	repo    proto.Repository
	// user is the caller's account, or nil when it has none.
	user proto.User
	// op is the session operation (download or upload). The SSH command
	// authorizes only the operation, and the transfer processor accepts
	// put-object and lock in either, so write commands check it here.
	op string
	// stdin bounds the bytes of each command the client sends. Upload
	// tells it while it reads object data, which does not count. Nil in
	// tests that call the backend directly.
	stdin *lfsCommandLimitReader
}

var _ transfer.Backend = &lfsTransfer{}

// errInvalidOid is returned when a client sends a malformed object ID. Object
// IDs are interpolated into storage paths, so anything outside the SHA-256
// alphabet is a path traversal attempt.
//
// It wraps transfer.ErrParseError so the processor answers with a 400 instead
// of falling through to a generic internal error, and lfs.ErrInvalidOIDFormat
// so callers can still test for the cause.
var errInvalidOid = fmt.Errorf("%w: %w", transfer.ErrParseError, lfs.ErrInvalidOIDFormat)

// errNilDeps is returned by Transfer when TransferDeps has no database or
// no store.
var errNilDeps = errors.New("lfs transfer: nil database or store")

// errReadOnlySession is returned for a write command (put-object, lock,
// unlock) sent in a download session, which needs only read access.
var errReadOnlySession = fmt.Errorf("%w: not allowed in a download session", transfer.ErrForbidden)

// errMirrorReadOnly is returned for an upload, a verify or a lock create on a
// mirror repository, in any session: a mirror holds what its remote holds, and
// only the server's own sync stores LFS objects in it. Unlock and the lock
// lists stay available, so a lock made before mirroring was turned on can still
// be removed.
var errMirrorReadOnly = fmt.Errorf("%w: %w", transfer.ErrForbidden, proto.ErrMirrorReadOnly)

// errObjectTooLarge is the failure of an upload batch or an upload of an
// object over the configured lfs.max_object_size.
var errObjectTooLarge = fmt.Errorf("%w: object too large", transfer.ErrForbidden)

// Transfer serves a git-lfs-transfer session for repo, reading the client's
// commands from in and answering on out, until the client quits or ctx is
// done. op is the session's operation, lfs.OperationDownload or
// lfs.OperationUpload, which the caller has authorized; user is the caller's
// account, or nil when it has none, which may not use locks.
func Transfer(ctx context.Context, in io.Reader, out io.Writer, deps TransferDeps, repo proto.Repository, user proto.User, op string) error {
	if op != lfs.OperationDownload && op != lfs.OperationUpload {
		return errors.New("invalid operation")
	}
	if deps.Config == nil {
		return config.ErrNilConfig
	}
	if deps.DB == nil || deps.Store == nil {
		return errNilDeps
	}

	logger := deps.Logger
	if logger == nil {
		logger = log.Default()
	}
	logger = logger.WithPrefix("lfs-transfer")
	stdin := newLFSCommandLimitReader(in, lfs.MaxBatchRequestSize)
	handler := transfer.NewPktline(stdin, out, &lfsLogger{logger})
	if repo == nil {
		logger.Error("no repository")
		return proto.ErrRepoNotFound
	}

	// Advertise capabilities.
	for _, capability := range transfer.Capabilities {
		if err := handler.WritePacketText(capability); err != nil {
			return lfsTransferError(ctx, fmt.Errorf("sending capability %s: %w", capability, err))
		}
	}

	if err := handler.WriteFlush(); err != nil {
		return lfsTransferError(ctx, fmt.Errorf("sending flush: %w", err))
	}

	repoID := strconv.FormatInt(repo.ID(), 10)
	cfg := deps.Config
	processor := transfer.NewProcessor(handler, &lfsTransfer{
		ctx:     ctx,
		cfg:     cfg,
		dbx:     deps.DB,
		store:   deps.Store,
		logger:  logger,
		storage: storage.NewLocal(filepath.Join(cfg.DataPath, "lfs", repoID)),
		repo:    repo,
		user:    user,
		op:      op,
		stdin:   stdin,
	}, &lfsLogger{logger})

	err := processCommands(processor, op, logger)
	if errors.Is(err, errLFSCommandTooLarge) {
		logger.Warn("closing session: client sent a command that is too large", "limit", lfs.MaxBatchRequestSize)
	}
	return lfsTransferError(ctx, err)
}

// lfsTransferError returns err, a failure of an LFS transfer, marked as a
// cancellation when it comes from the client going away mid-transfer, as a
// git service run for a client that went away is. That is not a server
// failure, and the caller logs it as such.
func lfsTransferError(ctx context.Context, err error) error {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, errLFSCommandTooLarge) {
		return err
	}
	if ctx.Err() != nil || gitserve.ClientGone(err) {
		return fmt.Errorf("%w: client went away: %w", context.Canceled, err)
	}
	return err
}

// processCommands runs the transfer processor's command loop. A panic in it
// ends the session with an error rather than the process: the processor
// trusts its input in places, for example it reads the argument of a
// "version" command without checking that one was sent. The panic is
// logged with its stack, which the session's error does not carry.
func processCommands(p *transfer.Processor, op string, logger *log.Logger) (err error) {
	defer func() {
		if r := recover(); r != nil {
			logger.Error("lfs transfer command processor panicked", "panic", r, "stack", string(debug.Stack()))
			err = fmt.Errorf("lfs transfer: command processor panicked: %v", r)
		}
	}()
	return p.ProcessCommands(op)
}

// tooLarge reports whether an object of size is over lfs.max_object_size.
func (t *lfsTransfer) tooLarge(size int64) bool {
	max := t.cfg.LFS.MaxObjectSize
	return max > 0 && size > max
}

// Batch implements transfer.Backend.
//
// Each object costs a storage stat and database lookups, so a batch holds at
// most lfs.MaxBatchObjects objects, as over HTTP.
func (t *lfsTransfer) Batch(op string, pointers []transfer.BatchItem, _ transfer.Args) ([]transfer.BatchItem, error) {
	if op == lfs.OperationUpload && t.repo.IsMirror() {
		return pointers, errMirrorReadOnly
	}

	if len(pointers) > lfs.MaxBatchObjects {
		t.logger.Warn("too many objects in batch request", "objects", len(pointers))
		return nil, fmt.Errorf("%w: too many objects in batch request: %d, the maximum is %d",
			transfer.ErrParseError, len(pointers), lfs.MaxBatchObjects)
	}

	for i := range pointers {
		p := transfer.Pointer{Oid: pointers[i].Oid, Size: pointers[i].Size}
		if !p.IsValid() {
			return pointers, errInvalidOid
		}
		if op == lfs.OperationUpload && t.tooLarge(pointers[i].Size) {
			return pointers, errObjectTooLarge
		}
	}

	// The batch's objects are looked up in one query, not one each.
	oids := make([]string, 0, len(pointers))
	for i := range pointers {
		oids = append(oids, pointers[i].Oid)
	}
	found, err := t.store.GetLFSObjectsByOids(t.ctx, t.dbx, t.repo.ID(), oids)
	if err != nil {
		return pointers, err
	}
	recorded := make(map[string]models.LFSObject, len(found))
	for _, obj := range found {
		recorded[obj.Oid] = obj
	}

	for i := range pointers {
		obj := recorded[pointers[i].Oid]

		fi, err := t.storage.Stat(path.Join("objects", pointers[i].RelativePath()))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return pointers, err
		}

		// The client's size is checked, never recorded: a batch only reads.
		// A file without a record (an upload that has not recorded it yet)
		// counts at the size it has on disk when downloading. An upload
		// session reports it missing, so the client sends it and the upload
		// records it.
		onDisk := err == nil && fi.Mode().IsRegular() && fi.Size() == pointers[i].Size
		if obj.ID != 0 {
			pointers[i].Present = onDisk && obj.Size == pointers[i].Size
		} else {
			pointers[i].Present = onDisk && t.op == lfs.OperationDownload
		}
	}

	return pointers, nil
}

// Download implements transfer.Backend.
func (t *lfsTransfer) Download(oid string, _ transfer.Args) (io.ReadCloser, int64, error) {
	p := transfer.Pointer{Oid: oid}
	if !p.IsValid() {
		return nil, 0, errInvalidOid
	}

	obj, err := t.storage.Open(path.Join("objects", p.RelativePath()))
	if err != nil {
		return nil, 0, err
	}
	stat, err := obj.Stat()
	if err != nil {
		return nil, 0, err
	}
	return obj, stat.Size(), nil
}

// Upload implements transfer.Backend.
func (t *lfsTransfer) Upload(oid string, size int64, r io.Reader, _ transfer.Args) error {
	p := transfer.Pointer{Oid: oid}
	if !p.IsValid() {
		// Consume the object data so the next command is read from the
		// right place in the stream.
		if r != nil {
			_, _ = io.Copy(io.Discard, r)
		}
		return errInvalidOid
	}

	// From here on the object data is read, or drained, up to its flush,
	// so its packets are not a command's arguments. Every return that
	// leaves data unread happens before this point, and the processor
	// then reads it as the next command, which does count.
	t.stdin.streamData(true)
	defer t.stdin.streamData(false)

	if t.op == lfs.OperationDownload {
		// Consume the object data so the next command is read from the
		// right place in the stream; nothing is stored.
		if r != nil {
			_, _ = io.Copy(io.Discard, r)
		}
		return errReadOnlySession
	}

	if t.repo.IsMirror() {
		// Consume the object data as in a download session.
		if r != nil {
			_, _ = io.Copy(io.Discard, r)
		}
		return errMirrorReadOnly
	}

	if r == nil {
		return fmt.Errorf("no reader: %w", transfer.ErrMissingData)
	}

	if size < 0 {
		_, _ = io.Copy(io.Discard, r)
		return fmt.Errorf("%w: invalid object size %d", transfer.ErrParseError, size)
	}

	if t.tooLarge(size) {
		_, _ = io.Copy(io.Discard, r)
		return errObjectTooLarge
	}

	// Read at most one byte past the declared size, then drain whatever is
	// left so the next command is read from the right place in the stream.
	err := lfs.StoreObject(t.ctx, t.storage, t.dbx, t.store, t.repo.ID(), oid, size, r)
	_, _ = io.Copy(io.Discard, r)
	if errors.Is(err, lfs.ErrObjectSizeMismatch) || errors.Is(err, lfs.ErrObjectOidMismatch) {
		return fmt.Errorf("%w: %w", transfer.ErrCorruptData, err)
	}
	if err != nil {
		t.logger.Errorf("error storing object: %v", err)
		// Recording the object fails on its foreign key if the repository
		// was deleted meanwhile; report that as the repository being gone.
		return store.RepoGoneError(t.ctx, t.store, t.dbx, t.repo.ID(), err)
	}

	return nil
}

// Verify implements transfer.Backend.
func (t *lfsTransfer) Verify(oid string, size int64, _ transfer.Args) (transfer.Status, error) {
	p := transfer.Pointer{Oid: oid}
	if !p.IsValid() {
		return transfer.NewStatus(transfer.StatusBadRequest, "invalid OID format"), nil
	}
	if t.repo.IsMirror() {
		return nil, errMirrorReadOnly
	}

	obj, err := t.store.GetLFSObjectByOid(t.ctx, t.dbx, t.repo.ID(), oid)
	if err != nil {
		if errors.Is(err, db.ErrRecordNotFound) {
			return transfer.NewStatus(transfer.StatusNotFound, "object not found"), nil
		}
		t.logger.Errorf("error getting object: %v", err)
		return nil, err
	}

	if obj.Size != size {
		t.logger.Debugf("size mismatch: %d != %d", obj.Size, size)
		return transfer.NewStatus(transfer.StatusConflict, "size mismatch"), nil
	}

	return transfer.SuccessStatus(), nil
}

type lfsLockBackend struct {
	*lfsTransfer
	args map[string]string
	user proto.User
}

var _ transfer.LockBackend = (*lfsLockBackend)(nil)

// LockBackend implements transfer.Backend.
func (t *lfsTransfer) LockBackend(args transfer.Args) transfer.LockBackend {
	user := t.user
	if user == nil {
		// Locks are owned by an account. A caller without one (an anonymous
		// key, or an initial_admin_keys key with no user row) can't hold or
		// list them. Returning nil here would make the transfer processor
		// panic on the first lock command, so refuse each one instead.
		t.logger.Debugf("no user, refusing lock commands, repo %s", t.repo.Name())
		return noUserLockBackend{}
	}

	return &lfsLockBackend{t, args, user}
}

// noUserLockBackend is the lock backend for a caller with no account. Every
// method returns transfer.ErrForbidden, which the processor sends back to the
// client as a 403 status.
type noUserLockBackend struct{}

var _ transfer.LockBackend = noUserLockBackend{}

// Create implements transfer.LockBackend.
func (noUserLockBackend) Create(string, string) (transfer.Lock, error) {
	return nil, errNoUserLocks
}

// Unlock implements transfer.LockBackend.
func (noUserLockBackend) Unlock(transfer.Lock) error {
	return errNoUserLocks
}

// FromPath implements transfer.LockBackend.
func (noUserLockBackend) FromPath(string) (transfer.Lock, error) {
	return nil, errNoUserLocks
}

// FromID implements transfer.LockBackend.
func (noUserLockBackend) FromID(string) (transfer.Lock, error) {
	return nil, errNoUserLocks
}

// Range implements transfer.LockBackend.
func (noUserLockBackend) Range(string, int, func(transfer.Lock) error) (string, error) {
	return "", errNoUserLocks
}

var errNoUserLocks = fmt.Errorf("%w: locks need a user account", transfer.ErrForbidden)

// lockForceKey is the unlock argument that asks to remove another user's
// lock, like force in the HTTP API's unlock request.
const lockForceKey = "force"

// lockIDKey is the list-lock argument that names one lock, like ?id= in the
// HTTP API's lock list.
const lockIDKey = "id"

var (
	errLockNotOwned        = fmt.Errorf("%w: lock belongs to another user", transfer.ErrForbidden)
	errForceUnlockNotAdmin = fmt.Errorf("%w: admin access required for force unlock", transfer.ErrForbidden)
)

// Create implements transfer.LockBackend.
func (l *lfsLockBackend) Create(lockPath string, refname string) (transfer.Lock, error) {
	if l.op == lfs.OperationDownload {
		return nil, errReadOnlySession
	}
	if l.repo.IsMirror() {
		return nil, errMirrorReadOnly
	}

	// Same rule as the HTTP locks API: a lock names one file in the working
	// tree, so "a.bin", "./a.bin" and "dir/../a.bin" cannot hold three locks.
	if err := lfs.ValidateLockPath(lockPath); err != nil {
		return nil, fmt.Errorf("%w: %w", transfer.ErrParseError, err)
	}

	var lock lfsLock
	if err := l.dbx.TransactionContext(l.ctx, func(tx *db.Tx) error {
		var err error
		lock.lock, err = l.store.CreateLFSLockForUser(l.ctx, tx, l.repo.ID(), l.user.ID(), lockPath, refname)
		return err
	}); err != nil {
		// A repository deleted meanwhile fails the insert on its foreign
		// key; report it as gone.
		if err := store.RepoGoneError(l.ctx, l.store, l.dbx, l.repo.ID(), err); errors.Is(err, proto.ErrRepoNotFound) {
			return nil, err
		}
		// Return conflict (409) if the lock already exists.
		if errors.Is(err, db.ErrDuplicateKey) {
			return nil, transfer.ErrConflict
		}
		l.logger.Errorf("error creating lock: %v", err)
		return nil, err
	}
	lock.lock.OwnerName = l.user.Username()
	lock.backend = l

	return &lock, nil
}

// FromID implements transfer.LockBackend.
//
// It finds the lock whoever owns it. Ownership is checked in Unlock, so
// unlocking another user's lock is refused rather than reported missing.
//
// An ID that is not a number is refused with transfer.ErrParseError, which
// the processor sends back to the client as a 400 status.
func (l *lfsLockBackend) FromID(id string) (transfer.Lock, error) {
	var lock lfsLock
	iid, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid lock id %q", transfer.ErrParseError, id)
	}

	if lock.lock, err = l.store.GetLFSLockByID(l.ctx, l.dbx, l.repo.ID(), iid); err != nil {
		if errors.Is(err, db.ErrRecordNotFound) {
			return nil, transfer.ErrNotFound
		}
		l.logger.Errorf("error getting lock: %v", err)
		return nil, err
	}

	lock.backend = l

	return &lock, nil
}

// FromPath implements transfer.LockBackend.
//
// Like FromID, it finds the lock whoever owns it: the processor uses it to
// name the owner of a conflicting lock and to answer list-lock path=.
func (l *lfsLockBackend) FromPath(lockPath string) (transfer.Lock, error) {
	var lock lfsLock
	var err error
	if lock.lock, err = l.store.GetLFSLockForPath(l.ctx, l.dbx, l.repo.ID(), lockPath); err != nil {
		if errors.Is(err, db.ErrRecordNotFound) {
			return nil, transfer.ErrNotFound
		}
		l.logger.Errorf("error getting lock: %v", err)
		return nil, err
	}

	lock.backend = l

	return &lock, nil
}

// Range implements transfer.LockBackend.
//
// The cursor is the ID of the last lock of the previous page, handed out as
// next-cursor; empty means the first page. Any other cursor is refused with
// transfer.ErrParseError, which the processor sends back to the client as a
// 400 status.
//
// With an id argument it lists only that lock, or none if the repository
// has no lock with that ID, and ignores the cursor, as the HTTP lock list
// does. An id that is not a positive int64 is refused the same way.
func (l *lfsLockBackend) Range(cursor string, limit int, fn func(transfer.Lock) error) (string, error) {
	if idStr, ok := l.args[lockIDKey]; ok && idStr != "" {
		id, err := strconv.ParseInt(idStr, 10, 64)
		if err != nil || id <= 0 {
			return "", fmt.Errorf("%w: invalid lock id %q", transfer.ErrParseError, idStr)
		}
		mlock, err := l.store.GetLFSLockByID(l.ctx, l.dbx, l.repo.ID(), id)
		if errors.Is(err, db.ErrRecordNotFound) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		return "", fn(&lfsLock{lock: mlock, backend: l})
	}

	var nextCursor string
	var locks []*lfsLock

	afterID, err := lfs.ParseLocksCursor(cursor)
	if err != nil {
		return "", fmt.Errorf("%w: invalid cursor %q", transfer.ErrParseError, cursor)
	}
	limit = lfs.ClampLocksLimit(limit)

	l.logger.Debug("getting locks", "limit", limit, "after", afterID)
	mlocks, err := l.store.GetLFSLocks(l.ctx, l.dbx, l.repo.ID(), afterID, limit)
	if err != nil {
		return "", err
	}
	nextCursor = lfs.NextLocksCursor(limit, mlocks)
	for _, mlock := range mlocks {
		locks = append(locks, &lfsLock{lock: mlock, backend: l})
	}

	for _, lock := range locks {
		if err := fn(lock); err != nil {
			return "", err
		}
	}

	return nextCursor, nil
}

// Unlock implements transfer.LockBackend.
func (l *lfsLockBackend) Unlock(lock transfer.Lock) error {
	if l.op == lfs.OperationDownload {
		return errReadOnlySession
	}

	id, err := strconv.ParseInt(lock.ID(), 10, 64)
	if err != nil {
		return err
	}

	// As over HTTP, force removes another user's lock and needs a server
	// admin; without it, only the owner may unlock.
	force, _ := strconv.ParseBool(l.args[lockForceKey])

	err = l.dbx.TransactionContext(l.ctx, func(tx *db.Tx) error {
		mlock, err := l.store.GetLFSLockByID(l.ctx, tx, l.repo.ID(), id)
		if err != nil {
			return err
		}
		switch {
		case force && !l.user.IsAdmin():
			return errForceUnlockNotAdmin
		case !force && mlock.UserID != l.user.ID():
			return errLockNotOwned
		}
		return l.store.DeleteLFSLock(l.ctx, tx, l.repo.ID(), id)
	})
	if err != nil {
		if errors.Is(err, db.ErrRecordNotFound) {
			return transfer.ErrNotFound
		}
		if errors.Is(err, transfer.ErrForbidden) {
			return err
		}
		l.logger.Error("error unlocking lock", "err", err)
		return err
	}

	return nil
}

// lfsLock is a Git LFS lock object.
// It implements transfer.Lock.
type lfsLock struct {
	lock    models.LFSLock
	backend *lfsLockBackend
}

var _ transfer.Lock = (*lfsLock)(nil)

// String implements fmt.Stringer, which is how the transfer library's debug
// log prints a lock.
func (l *lfsLock) String() string {
	return fmt.Sprintf("id=%s path=%q ownername=%q", l.ID(), l.Path(), l.OwnerName())
}

// AsArguments implements transfer.Lock.
func (l *lfsLock) AsArguments() []string {
	return []string{
		fmt.Sprintf("id=%s", l.ID()),
		fmt.Sprintf("path=%s", l.Path()),
		fmt.Sprintf("locked-at=%s", l.FormattedTimestamp()),
		fmt.Sprintf("ownername=%s", l.OwnerName()),
	}
}

// AsLockSpec implements transfer.Lock.
func (l *lfsLock) AsLockSpec(ownerID bool) ([]string, error) {
	id := l.ID()
	spec := []string{
		fmt.Sprintf("lock %s", id),
		fmt.Sprintf("path %s %s", id, l.Path()),
		fmt.Sprintf("locked-at %s %s", id, l.FormattedTimestamp()),
		fmt.Sprintf("ownername %s %s", id, l.OwnerName()),
	}

	if ownerID {
		who := "theirs"
		if l.lock.UserID == l.backend.user.ID() {
			who = "ours"
		}

		spec = append(spec, fmt.Sprintf("owner %s %s", id, who))
	}

	return spec, nil
}

// FormattedTimestamp implements transfer.Lock.
func (l *lfsLock) FormattedTimestamp() string {
	return l.lock.CreatedAt.Format(time.RFC3339)
}

// ID implements transfer.Lock.
func (l *lfsLock) ID() string {
	return strconv.FormatInt(l.lock.ID, 10)
}

// OwnerName implements transfer.Lock.
func (l *lfsLock) OwnerName() string {
	return l.lock.OwnerName
}

// Path implements transfer.Lock.
func (l *lfsLock) Path() string {
	return l.lock.Path
}

// Unlock implements transfer.Lock.
func (l *lfsLock) Unlock() error {
	return l.backend.Unlock(l)
}
