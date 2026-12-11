package proto

import (
	"errors"
	"fmt"
)

var (
	// ErrUnauthorized is returned when the user is not authorized to perform action.
	ErrUnauthorized = errors.New("unauthorized")
	// ErrInvalidRemote is returned when a repository import remote is invalid.
	ErrInvalidRemote = errors.New("remote must be a network URL")
	// ErrImportFailed is returned when cloning an import remote fails. It
	// carries no detail on purpose: the git error would tell the importing
	// user whether a host is up, which port answered, and what it said.
	ErrImportFailed = errors.New("import failed")
	// ErrImportsDisabled is returned when the server has turned imports off,
	// which it does when the installed git is too old to enforce the remote
	// validation, and once it starts shutting down. The reason stays in the
	// server log.
	ErrImportsDisabled = errors.New("imports are disabled on this server")
	// ErrTooManyImports is returned when the server, or the importing user,
	// already runs as many imports at once as it allows.
	ErrTooManyImports = errors.New("too many imports in progress; try again later")
	// ErrRepoLimitReached is returned when creating a repository would take
	// its creator past max_repos_per_user.
	ErrRepoLimitReached = errors.New("repository limit reached")
	// ErrTooManyTokens is returned when creating an access token would give
	// a user more than MaxAccessTokensPerUser unexpired tokens.
	ErrTooManyTokens = fmt.Errorf("a user can have at most %d unexpired access tokens; delete one first", MaxAccessTokensPerUser)
	// ErrAnonymousPrivate is returned when an anonymous caller creates a
	// repository without choosing its visibility while default_private is
	// set. The repository would be private and owned by the default admin,
	// so its creator could not reach it.
	ErrAnonymousPrivate = errors.New("new repositories are private by default on this server, and an anonymous user cannot access a private repository")
	// ErrMirrorReadOnly is returned for a push, branch delete or tag delete
	// on a mirror. A mirror sync makes the repository's branches and tags
	// match the remote again, so the change would be silently undone.
	ErrMirrorReadOnly = errors.New("repository is a mirror; its branches and tags follow the remote and the next sync would undo this change, so turn mirroring off first")
	// ErrFileNotFound is returned when the file is not found.
	ErrFileNotFound = errors.New("file not found")
	// ErrLookupFailed wraps a lookup that failed, as when the database is
	// down, where the caller needed its answer to decide. It is a server
	// fault, not a refusal: transports answer it with a fixed message and
	// keep the wrapped cause in the server log.
	ErrLookupFailed = errors.New("lookup failed")
	// ErrRepoNotFound is returned when a repository is not found.
	ErrRepoNotFound = errors.New("repository not found")
	// ErrInvalidObjectFormat is returned for a repository object format
	// that is not sha1 or sha256.
	ErrInvalidObjectFormat = errors.New("invalid object format")
	// ErrRepoExist is returned when a repository already exists.
	ErrRepoExist = errors.New("repository already exists")
	// ErrUserNotFound is returned when a user is not found.
	ErrUserNotFound = errors.New("user not found")
	// ErrUserOwnsRepos is returned when deleting a user who still owns
	// repositories.
	ErrUserOwnsRepos = errors.New("user still owns repositories; delete them first")
	// ErrPublicKeyNotFound is returned when a user does not have a public key.
	ErrPublicKeyNotFound = errors.New("public key not found")
	// ErrTokenNotFound is returned when a token is not found.
	ErrTokenNotFound = errors.New("token not found")
	// ErrTokenExpired is returned when a token is expired.
	ErrTokenExpired = errors.New("token expired")
	// ErrCollaboratorNotFound is returned when a collaborator is not found.
	ErrCollaboratorNotFound = errors.New("collaborator not found")
	// ErrCollaboratorExist is returned when a collaborator already exists.
	ErrCollaboratorExist = errors.New("collaborator already exists")
	// ErrWebhookNotFound is returned when a repository has no webhook with
	// the given ID.
	ErrWebhookNotFound = errors.New("webhook not found")
	// ErrDeliveryNotFound is returned when a webhook has no delivery with
	// the given ID.
	ErrDeliveryNotFound = errors.New("webhook delivery not found")
	// ErrServerFault replaces an unexpected failure, such as a database
	// error, of a change a client asked for. The cause stays in the server
	// log; the client is told only that the change failed.
	ErrServerFault = errors.New("the server could not complete the request; try again later")
)

// MaxAccessTokensPerUser is how many unexpired access tokens a user can
// have. Every token is a credential that stays valid until it expires or is
// deleted, and "token list" returns all of them, so the number is bounded.
const MaxAccessTokensPerUser = 100
