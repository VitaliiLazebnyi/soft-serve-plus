package backend

import (
	"context"
	"errors"
	"strings"

	"github.com/charmbracelet/soft-serve/pkg/access"
	"github.com/charmbracelet/soft-serve/pkg/db"
	"github.com/charmbracelet/soft-serve/pkg/db/models"
	"github.com/charmbracelet/soft-serve/pkg/proto"
	"github.com/charmbracelet/soft-serve/pkg/store"
	"github.com/charmbracelet/soft-serve/pkg/webhook"
)

// AddCollaborator adds a collaborator to a repository. actor is the user
// who adds it, the sender of the webhook event; nil is no user. ctx carries
// only the session's public key, which IsServerAdmin honours.
func (d *Backend) AddCollaborator(ctx context.Context, actor proto.User, repo string, username string, level access.Level) error {
	username = strings.ToLower(username)
	if err := proto.ValidateUsername(username); err != nil {
		return err
	}

	r, err := d.Repository(ctx, proto.SanitizeRepo(repo))
	if err != nil {
		return err
	}
	return d.addCollaborator(ctx, actor, r, username, level)
}

// AddResolvedCollaborator is AddCollaborator for r, a repository the caller
// looked up and authorized before: see lockResolved.
func (d *Backend) AddResolvedCollaborator(ctx context.Context, actor proto.User, r proto.Repository, username string, level access.Level) error {
	username = strings.ToLower(username)
	if err := proto.ValidateUsername(username); err != nil {
		return err
	}
	return d.addCollaborator(ctx, actor, r, username, level)
}

// addCollaborator adds username, valid and lowercase, as a collaborator of
// r, and announces it. The row is added only while r still has its name:
// the event names r, so the row must be r's.
func (d *Backend) addCollaborator(ctx context.Context, actor proto.User, r proto.Repository, username string, level access.Level) error {
	repo := r.Name()
	if err := d.db.TransactionContext(ctx, func(tx *db.Tx) error {
		if _, err := d.lockResolved(ctx, tx, repo, r.ID()); err != nil {
			return err
		}
		// Without the user, the insert fails on a NOT NULL constraint. The
		// row lock keeps the user from being deleted before the insert.
		if _, err := d.store.FindUserByUsernameForUpdate(ctx, tx, username); err != nil {
			return userNotFound(err)
		}
		return d.store.AddCollabByUsernameAndRepo(ctx, tx, username, repo, level)
	}); err != nil {
		// A repository deleted or renamed meanwhile is gone.
		if err := store.RepoGoneError(ctx, d.store, d.db, r.ID(), wrapRepoError(err)); errors.Is(err, proto.ErrRepoNotFound) {
			return err
		}
		if errors.Is(err, db.ErrDuplicateKey) {
			return proto.ErrCollaboratorExist
		}

		return err
	}

	// The collaborator is committed, so an event problem is logged, not returned.
	ctx, cancel := afterChangeContext(ctx)
	defer cancel()
	wh, err := d.webhooks.NewCollaboratorEvent(ctx, actor, r, username, webhook.CollaboratorEventAdded)
	if err != nil {
		d.logger.Error("collaborator added but webhook event skipped", "repo", repo, "user", username, "err", err)
		return nil
	}

	d.sendAfterChange(ctx, wh)
	return nil
}

// Collaborator is a repository collaborator and their access level.
type Collaborator struct {
	Username    string
	AccessLevel access.Level
}

// Collaborators returns the collaborators of a repository with their access
// levels.
func (d *Backend) Collaborators(ctx context.Context, repo string) ([]Collaborator, error) {
	return d.collaborators(ctx, repo, 0)
}

// ResolvedCollaborators is Collaborators for r, a repository the caller
// looked up and authorized before: another repository under r's name by
// the time they are read is proto.ErrRepoNotFound.
func (d *Backend) ResolvedCollaborators(ctx context.Context, r proto.Repository) ([]Collaborator, error) {
	return d.collaborators(ctx, r.Name(), r.ID())
}

// collaborators is Collaborators, which with id other than 0 lists them
// only while repo is the repository with ID id. The collaborators are read
// by the ID the lookup found, so a rename and a create committed after the
// lookup cannot put another repository's collaborators in the list.
func (d *Backend) collaborators(ctx context.Context, repo string, id int64) ([]Collaborator, error) {
	repo = proto.SanitizeRepo(repo)
	var users []models.User
	var collabs []models.Collab
	if err := d.db.ReadTransactionContext(ctx, func(tx *db.Tx) error {
		// An ID read returns an empty list for a missing repository, so
		// look it up first.
		m, err := d.store.GetRepoByName(ctx, tx, repo)
		if err != nil {
			return err
		}
		if id != 0 && m.ID != id {
			return proto.ErrRepoNotFound
		}

		users, err = d.store.ListCollabsByRepoIDAsUsers(ctx, tx, m.ID)
		if err != nil {
			return err
		}

		collabs, err = d.store.ListCollabsByRepoID(ctx, tx, m.ID)
		return err
	}); err != nil {
		return nil, wrapRepoError(err)
	}

	levels := make(map[int64]access.Level, len(collabs))
	for _, c := range collabs {
		levels[c.UserID] = c.AccessLevel
	}

	list := make([]Collaborator, 0, len(users))
	for _, u := range users {
		// The two reads can see different rows when another transaction
		// commits in between; list only collaborators whose level is known.
		level, ok := levels[u.ID]
		if !ok {
			continue
		}
		list = append(list, Collaborator{Username: u.Username, AccessLevel: level})
	}

	return list, nil
}

// IsCollaborator returns user's access level on r and true if user is a
// collaborator of r. A user who is not a collaborator, and a nil user or
// repository, give (-1, false, nil); the error is only set when the lookup
// itself fails.
//
// The row is looked up by user and repository ID, not by name: an SSH
// session resolves its user once, and if that account is renamed and
// another takes the old name, the session must keep its own account's
// rows, not get the other account's.
func (d *Backend) IsCollaborator(ctx context.Context, r proto.Repository, user proto.User) (access.Level, bool, error) {
	if r == nil || user == nil || user.ID() == 0 {
		return -1, false, nil
	}

	m, err := d.store.GetCollabByUserIDAndRepoID(ctx, d.db, user.ID(), r.ID())
	if err != nil {
		if errors.Is(err, db.ErrRecordNotFound) {
			return -1, false, nil
		}
		return -1, false, err
	}

	return m.AccessLevel, m.ID > 0, nil
}

// RemoveCollaborator removes a collaborator from a repository. actor is
// the user who removes it, the sender of the webhook event; nil is no user.
// ctx carries only the session's public key, which IsServerAdmin honours.
func (d *Backend) RemoveCollaborator(ctx context.Context, actor proto.User, repo string, username string) error {
	username = strings.ToLower(username)
	if err := proto.ValidateUsername(username); err != nil {
		return err
	}

	r, err := d.Repository(ctx, proto.SanitizeRepo(repo))
	if err != nil {
		return err
	}
	return d.removeCollaborator(ctx, actor, r, username)
}

// RemoveResolvedCollaborator is RemoveCollaborator for r, a repository the
// caller looked up and authorized before: see lockResolved.
func (d *Backend) RemoveResolvedCollaborator(ctx context.Context, actor proto.User, r proto.Repository, username string) error {
	username = strings.ToLower(username)
	if err := proto.ValidateUsername(username); err != nil {
		return err
	}
	return d.removeCollaborator(ctx, actor, r, username)
}

// removeCollaborator removes username, valid and lowercase, as a
// collaborator of r, and announces it. The row is removed only while r
// still has its name.
func (d *Backend) removeCollaborator(ctx context.Context, actor proto.User, r proto.Repository, username string) error {
	repo := r.Name()

	// The event reads the collaborator row, so it is built before the
	// removal. Failing to build it does not stop the removal: a missing
	// collaborator is reported by the removal itself, and any other failure
	// is logged once the removal is done.
	wh, whErr := d.webhooks.NewCollaboratorEvent(ctx, actor, r, username, webhook.CollaboratorEventRemoved)

	if err := d.db.TransactionContext(ctx, func(tx *db.Tx) error {
		if _, err := d.lockResolved(ctx, tx, repo, r.ID()); err != nil {
			return wrapRepoError(err)
		}
		return d.store.RemoveCollabByUsernameAndRepo(ctx, tx, username, repo)
	}); err != nil {
		if errors.Is(err, db.ErrRecordNotFound) {
			return proto.ErrCollaboratorNotFound
		}

		return err
	}

	// The removal is committed, so the event is sent without affecting the result.
	if whErr != nil {
		d.logger.Error("collaborator removed but webhook event skipped", "repo", repo, "user", username, "err", whErr)
		return nil
	}
	d.sendAfterChange(ctx, wh)
	return nil
}
