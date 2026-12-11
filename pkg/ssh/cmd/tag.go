package cmd

import (
	"errors"
	"fmt"

	"github.com/charmbracelet/soft-serve/git"
	"github.com/charmbracelet/soft-serve/internal/termtext"
	"github.com/charmbracelet/soft-serve/pkg/access"
	"github.com/charmbracelet/soft-serve/pkg/proto"
	"github.com/spf13/cobra"
)

func (cmds *Commands) tagCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tag",
		Short: "Manage repository tags",
	}

	cmd.AddCommand(
		cmds.tagListCommand(),
		cmds.tagDeleteCommand(),
	)

	return cmd
}

func (cmds *Commands) tagListCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "list REPOSITORY",
		Aliases: []string{"ls"},
		Short:   "List repository tags",
		Args:    cobra.ExactArgs(1),
		RunE: cmds.withRepo(access.ReadOnlyAccess, func(cmd *cobra.Command, _ []string, rr proto.Repository, _ access.Level) error {
			r, err := cmds.openRepository(cmd.Context(), rr)
			if err != nil {
				return err
			}

			tags, err := r.Tags()
			if err != nil {
				return cmds.gitFailed(cmd.Context(), "list tags", rr.Name(), err)
			}
			for _, t := range tags {
				// A ref name cannot hold C0 controls, but it can hold
				// C1 ones encoded as UTF-8.
				cmd.Println(termtext.Sanitize(t))
			}

			return nil
		}),
	}

	return cmd
}

func (cmds *Commands) tagDeleteCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "delete REPOSITORY TAG",
		Aliases: []string{"remove", "rm", "del"},
		Short:   "Delete a tag",
		Args:    cobra.ExactArgs(2),
		RunE: cmds.withRepo(access.ReadWriteAccess, func(cmd *cobra.Command, args []string, rr proto.Repository, _ access.Level) error {
			ctx, err := cmds.eventSenderContext(cmd.Context())
			if err != nil {
				return err
			}
			if rr.IsMirror() {
				return proto.ErrMirrorReadOnly
			}

			r, err := cmds.openRepository(cmd.Context(), rr)
			if err != nil {
				return err
			}

			tag := args[1]
			tags, err := r.Tags()
			if err != nil {
				return cmds.gitFailed(cmd.Context(), "list tags", rr.Name(), err)
			}
			var exists bool
			for _, t := range tags {
				if tag == t {
					exists = true
					break
				}
			}

			if !exists {
				return git.ErrReferenceNotExist
			}

			// The event needs only the ID the ref holds. Reading the
			// tagged commit would fail for a tag on a tree or a blob, or
			// on a commit git cannot parse, and such a tag must still be
			// deletable. The tag was just listed, so a failure to read
			// or delete it is the server's: it is logged, and the client
			// gets a generic error. So is a delete of the same tag that
			// another session finished in between: this one then fails
			// with errGitFailed, and git's error is logged at Error.
			tagID, err := r.ShowRefVerify(git.RefsTags + tag)
			if err != nil {
				return cmds.gitFailed(ctx, "read tag", rr.Name(), err)
			}

			if err := cmds.runDeleteHooks(ctx, rr, git.RefsTags+tag, tagID); err != nil {
				return err
			}

			// Only the ref the hooks approved is deleted, not one a
			// concurrent push moved in the meantime.
			if err := r.DeleteRef(git.RefsTags+tag, tagID); err != nil {
				if errors.Is(err, git.ErrRefChanged) {
					return fmt.Errorf("tag %q changed while it was being deleted, nothing was deleted: try again", tag)
				}
				return cmds.gitFailed(ctx, "delete tag", rr.Name(), err)
			}

			// The tag is already deleted, so a failed event is logged rather
			// than reported as a failed command. The event is built and sent
			// even if the session ends now, in the background like the
			// backend's own events.
			if err := cmds.be.SendBranchTagEvent(ctx, proto.UserFromContext(ctx), rr, git.RefsTags+tag, tagID, git.ZeroIDOf(tagID)); err != nil {
				cmds.logger.Error("tag deleted but webhook event skipped", "err", err, "repo", rr.Name())
			}
			cmds.runPostDeleteHooks(ctx, rr, git.RefsTags+tag, tagID)
			return nil
		}),
	}

	return cmd
}
