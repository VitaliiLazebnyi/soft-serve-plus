package cmd

import (
	"context"
	"errors"

	"github.com/charmbracelet/soft-serve/pkg/backend"
	"github.com/charmbracelet/soft-serve/pkg/db"
	"github.com/charmbracelet/soft-serve/pkg/proto"
	"github.com/charmbracelet/soft-serve/pkg/webhook"
)

// refusals are the errors of a user, key, token, webhook, collaborator,
// repository setting, delete or server settings command that
// the client may be told: the request was wrong, or not allowed, and the
// message says why. Any other error from the backend is a fault of the
// server, or a database error whose wording (a constraint name, a
// statement, a duplicate key) the client must not see; see clientError.
var refusals = []error{
	proto.ErrUnauthorized,
	proto.ErrInvalidUsername,
	proto.ErrUserNotFound,
	proto.ErrUserOwnsRepos,
	proto.ErrPublicKeyNotFound,
	proto.ErrTokenNotFound,
	proto.ErrTooManyTokens,
	proto.ErrRepoNotFound,
	proto.ErrWebhookNotFound,
	proto.ErrDeliveryNotFound,
	proto.ErrServerFault,
	proto.ErrCollaboratorNotFound,
	proto.ErrCollaboratorExist,
	proto.ErrMirrorReadOnly,
	backend.ErrSessionKeyRemoved,
	backend.ErrLastPublicKey,
	webhook.ErrTooManyWebhooks,
	webhook.ErrWebhookInactive,
	webhook.ErrInvalidContentType,
	webhook.ErrInvalidEvent,
	webhook.ErrInvalidScheme,
	webhook.ErrPrivateIP,
	webhook.ErrInvalidURL,
	context.Canceled,
	context.DeadlineExceeded,
}

// errAlreadyExists answers a create or rename onto a username, or an add of
// a public key, that another row already holds. The database does not say
// which of the two collided, and the message does not need to: the caller
// is a signed-in user, and repository create already answers "already
// exists" for a taken name. It is the caller's mistake, not a fault of
// the server, so it is not logged as one.
var errAlreadyExists = errors.New("username or public key already exists")

// clientError returns err, the failure of the backend call what, for the
// client: a failed lookup (proto.ErrLookupFailed) as lookupFailed answers
// it, a refusal (see refusals) unchanged, a duplicate key as
// errAlreadyExists without the database's wording, and anything else, such
// as a foreign key failure, logged with its cause and replaced by
// proto.ErrServerFault. A failure that came with ctx ending is logged at
// Debug: the client went away, the server did not fail.
func (cmds *Commands) clientError(ctx context.Context, what string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, proto.ErrLookupFailed) {
		return lookupFailed(ctx, cmds.logger, what, err)
	}
	// The refusals of the repository commands are the backend's: it knows
	// which of its errors carry a fixed message.
	if backend.IsRefusal(err) {
		return err
	}
	for _, r := range refusals {
		if errors.Is(err, r) {
			return err
		}
	}
	if errors.Is(err, db.ErrDuplicateKey) {
		return errAlreadyExists
	}
	if ctx.Err() != nil {
		cmds.logger.Debug("failed to "+what, "err", err)
	} else {
		cmds.logger.Error("failed to "+what, "err", err)
	}
	return proto.ErrServerFault
}
