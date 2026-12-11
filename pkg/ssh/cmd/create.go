package cmd

import (
	"errors"
	"fmt"

	"github.com/charmbracelet/soft-serve/pkg/proto"
	"github.com/spf13/cobra"
)

// createCommand is the command for creating a new repository.
func (cmds *Commands) createCommand() *cobra.Command {
	var private bool
	var description string
	var projectName string
	var hidden bool
	var objectFormat string

	cmd := &cobra.Command{
		Use:               "create REPOSITORY",
		Short:             "Create a new repository",
		Args:              cobra.ExactArgs(1),
		PersistentPreRunE: cmds.checkIfRepoCollab,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			cfg := cmds.cfg
			be := cmds.be
			user := proto.UserFromContext(ctx)
			name := args[0]
			private, err := cmds.privateOrDefault(cmd, private)
			if err != nil {
				return err
			}
			r, err := be.CreateRepository(ctx, name, user, proto.RepositoryOptions{
				Private:     private,
				Description: description,
				ProjectName: projectName,
				Hidden:      hidden,
				// Empty without the flag: the server's
				// default_object_format.
				ObjectFormat: objectFormat,
			})
			if err != nil {
				return cmds.createFailed(ctx, "create repository", err)
			}

			cloneurl := fmt.Sprintf("%s/%s.git", cfg.SSH.PublicURL, r.Name())
			cmd.PrintErrf("Created repository %s\n", r.Name())
			cmd.Println(cloneurl)

			return nil
		},
	}

	cmd.Flags().BoolVarP(&private, "private", "p", false, "make the repository private (default: the server's default_private)")
	cmd.Flags().StringVarP(&description, "description", "d", "", "set the repository description")
	cmd.Flags().StringVarP(&projectName, "name", "n", "", "set the project name")
	cmd.Flags().BoolVarP(&hidden, "hidden", "H", false, "hide the repository from the UI")
	cmd.Flags().StringVar(&objectFormat, "object-format", "", "hash algorithm of the repository, sha1 or sha256 (default: the server's default_object_format)")

	return cmd
}

// privateOrDefault returns the visibility for a new repository: the value of
// the --private flag when it was given, and the server's default otherwise
// (see Backend.DefaultPrivate). A bool flag alone cannot tell
// "--private=false" from no flag.
func (cmds *Commands) privateOrDefault(cmd *cobra.Command, private bool) (bool, error) {
	if cmd.Flags().Changed("private") {
		return private, nil
	}
	ctx := cmd.Context()
	private, err := cmds.be.DefaultPrivate(ctx, proto.UserFromContext(ctx))
	if errors.Is(err, proto.ErrAnonymousPrivate) {
		return false, fmt.Errorf("%w; use a key registered to an account, or pass --private=false to create a public repository", err)
	}
	return private, err
}
