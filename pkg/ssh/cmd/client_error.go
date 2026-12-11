package cmd

import (
	"context"
	"errors"

	"github.com/charmbracelet/soft-serve/pkg/backend"
	"github.com/charmbracelet/soft-serve/pkg/proto"
	"github.com/charmbracelet/soft-serve/pkg/webhook"
)

// refusals are the errors of a user, key, token or webhook command that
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

// clientError returns err, the failure of the backend call what, for the
// client: a refusal (see refusals) unchanged, and anything else, such as a
// foreign key failure or a duplicate key, which would tell a user which
// usernames exist, logged with its cause and replaced by
// proto.ErrServerFault. A failure that came with ctx ending is logged at
// Debug: the client went away, the server did not fail.
func (cmds *Commands) clientError(ctx context.Context, what string, err error) error {
	if err == nil {
		return nil
	}
	for _, r := range refusals {
		if errors.Is(err, r) {
			return err
		}
	}
	if ctx.Err() != nil {
		cmds.logger.Debug("failed to "+what, "err", err)
	} else {
		cmds.logger.Error("failed to "+what, "err", err)
	}
	return proto.ErrServerFault
}
