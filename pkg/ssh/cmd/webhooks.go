package cmd

import (
	"fmt"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2/table"
	"github.com/charmbracelet/soft-serve/internal/termtext"
	"github.com/charmbracelet/soft-serve/pkg/access"
	"github.com/charmbracelet/soft-serve/pkg/backend"
	"github.com/charmbracelet/soft-serve/pkg/proto"
	"github.com/charmbracelet/soft-serve/pkg/webhook"
	"github.com/dustin/go-humanize"
	"github.com/google/uuid"
	"github.com/spf13/cobra"
)

func (cmds *Commands) webhookCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "webhook",
		Aliases: []string{"webhooks"},
		Short:   "Manage repository webhooks",
	}

	cmd.AddCommand(
		cmds.webhookListCommand(),
		cmds.webhookCreateCommand(),
		cmds.webhookDeleteCommand(),
		cmds.webhookUpdateCommand(),
		cmds.webhookDeliveriesCommand(),
	)

	return cmd
}

// webhookEventNames returns the names of the webhook events, for the help
// of the --events flags.
func webhookEventNames() string {
	events := webhook.Events()
	names := make([]string, len(events))
	for i, e := range events {
		names[i] = e.String()
	}
	return strings.Join(names, ", ")
}

func (cmds *Commands) webhookListCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list REPOSITORY",
		Short: "List repository webhooks",
		Args:  cobra.ExactArgs(1),
		RunE: cmds.withRepo(access.AdminAccess, func(cmd *cobra.Command, args []string, repo proto.Repository, _ access.Level) error {
			ctx := cmd.Context()
			be := cmds.be

			webhooks, err := be.ListWebhooks(ctx, repo)
			if err != nil {
				return cmds.clientError(ctx, "list webhooks", err)
			}

			tbl := table.New().Headers("ID", "URL", "Events", "Active", "Created At", "Updated At")
			for _, h := range webhooks {
				events := make([]string, len(h.Events))
				for i, e := range h.Events {
					events[i] = e.String()
				}

				tbl = tbl.Row(
					strconv.FormatInt(h.ID, 10),
					termtext.Sanitize(h.URL),
					strings.Join(events, ","),
					strconv.FormatBool(h.Active),
					humanize.Time(h.CreatedAt),
					humanize.Time(h.UpdatedAt),
				)
			}
			cmd.Println(tbl)
			return nil
		}),
	}

	return cmd
}

func (cmds *Commands) webhookCreateCommand() *cobra.Command {
	var events []string
	var secret string
	var active bool
	var contentType string
	cmd := &cobra.Command{
		Use:   "create REPOSITORY URL",
		Short: "Create a repository webhook",
		Args:  cobra.ExactArgs(2),
		RunE: cmds.withRepo(access.AdminAccess, func(cmd *cobra.Command, args []string, repo proto.Repository, _ access.Level) error {
			ctx := cmd.Context()
			be := cmds.be

			evs, err := parseWebhookEvents(events)
			if err != nil {
				return err
			}

			ct, err := parseWebhookContentType(contentType)
			if err != nil {
				return err
			}

			url := termtext.Sanitize(args[1])
			return cmds.clientError(ctx, "create webhook", be.CreateWebhook(ctx, repo, backend.WebhookInput{URL: strings.TrimSpace(url), ContentType: ct, Secret: secret, Events: evs, Active: active}))
		}),
	}

	cmd.Flags().StringSliceVarP(&events, "events", "e", nil, fmt.Sprintf("events to trigger the webhook, available events are (%s)", webhookEventNames()))
	cmd.Flags().StringVarP(&secret, "secret", "s", "", "secret to sign the webhook payload")
	cmd.Flags().BoolVarP(&active, "active", "a", true, "whether the webhook is active")
	cmd.Flags().StringVarP(&contentType, "content-type", "c", "json", "content type of the webhook payload, can be either `json` or `form`")

	return cmd
}

// parseWebhookEvents parses the --events flag values of create and update.
func parseWebhookEvents(events []string) ([]webhook.Event, error) {
	evs := make([]webhook.Event, 0, len(events))
	for _, e := range events {
		ev, err := webhook.ParseEvent(e)
		if err != nil {
			return nil, fmt.Errorf("invalid event: %w", err)
		}

		evs = append(evs, ev)
	}

	return evs, nil
}

// parseWebhookContentType parses the --content-type flag value of create and
// update: "json" or "form", ignoring case and surrounding spaces.
func parseWebhookContentType(s string) (webhook.ContentType, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "json":
		return webhook.ContentTypeJSON, nil
	case "form":
		return webhook.ContentTypeForm, nil
	default:
		return -1, webhook.ErrInvalidContentType
	}
}

func (cmds *Commands) webhookDeleteCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "delete REPOSITORY WEBHOOK_ID",
		Short: "Delete a repository webhook",
		Args:  cobra.ExactArgs(2),
		RunE: cmds.withRepo(access.AdminAccess, func(cmd *cobra.Command, args []string, repo proto.Repository, _ access.Level) error {
			ctx := cmd.Context()
			be := cmds.be

			id, err := strconv.ParseInt(args[1], 10, 64)
			if err != nil {
				return fmt.Errorf("invalid webhook ID: %w", err)
			}

			return cmds.clientError(ctx, "delete webhook", be.DeleteWebhook(ctx, repo, id))
		}),
	}

	return cmd
}

func (cmds *Commands) webhookUpdateCommand() *cobra.Command {
	var events []string
	var secret string
	var active string
	var contentType string
	var url string
	cmd := &cobra.Command{
		Use:   "update REPOSITORY WEBHOOK_ID",
		Short: "Update a repository webhook",
		Args:  cobra.ExactArgs(2),
		RunE: cmds.withRepo(access.AdminAccess, func(cmd *cobra.Command, args []string, repo proto.Repository, _ access.Level) error {
			ctx := cmd.Context()
			be := cmds.be

			id, err := strconv.ParseInt(args[1], 10, 64)
			if err != nil {
				return fmt.Errorf("invalid webhook ID: %w", err)
			}

			wh, err := be.Webhook(ctx, repo, id)
			if err != nil {
				return cmds.clientError(ctx, "get webhook", err)
			}

			// A flag given on the command line replaces the stored value, even
			// when it is empty: --secret= removes the secret and --events=
			// unsubscribes from every event. Flags left out keep their value.
			flags := cmd.Flags()

			newURL := wh.URL
			if flags.Changed("url") {
				// Normalise the same way create does.
				newURL = strings.TrimSpace(termtext.Sanitize(url))
			}

			newSecret := wh.Secret
			if flags.Changed("secret") {
				newSecret = secret
			}

			newActive := wh.Active
			if flags.Changed("active") {
				active, err := parseBool(active)
				if err != nil {
					return fmt.Errorf("--active: %w", err)
				}

				newActive = active
			}

			newContentType := wh.ContentType
			if flags.Changed("content-type") {
				newContentType, err = parseWebhookContentType(contentType)
				if err != nil {
					return err
				}
			}

			newEvents := wh.Events
			if flags.Changed("events") {
				newEvents, err = parseWebhookEvents(events)
				if err != nil {
					return err
				}
			}

			return cmds.clientError(ctx, "update webhook", be.UpdateWebhook(ctx, repo, id, backend.WebhookInput{URL: newURL, ContentType: newContentType, Secret: newSecret, Events: newEvents, Active: newActive}))
		}),
	}

	cmd.Flags().StringSliceVarP(&events, "events", "e", nil, fmt.Sprintf("events to trigger the webhook, replacing the current ones; available events are (%s); pass --events= to remove them all", webhookEventNames()))
	cmd.Flags().StringVarP(&secret, "secret", "s", "", "secret to sign the webhook payload; pass --secret= to remove it")
	cmd.Flags().StringVarP(&active, "active", "a", "", "whether the webhook is active")
	cmd.Flags().StringVarP(&contentType, "content-type", "c", "", "content type of the webhook payload, can be either `json` or `form`")
	cmd.Flags().StringVarP(&url, "url", "u", "", "webhook URL")

	return cmd
}

func (cmds *Commands) webhookDeliveriesCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "deliveries",
		Short:   "Manage webhook deliveries",
		Aliases: []string{"delivery", "deliver"},
	}

	cmd.AddCommand(
		cmds.webhookDeliveriesListCommand(),
		cmds.webhookDeliveriesRedeliverCommand(),
		cmds.webhookDeliveriesGetCommand(),
	)

	return cmd
}

func (cmds *Commands) webhookDeliveriesListCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list REPOSITORY WEBHOOK_ID",
		Short: "List webhook deliveries",
		Args:  cobra.ExactArgs(2),
		RunE: cmds.withRepo(access.AdminAccess, func(cmd *cobra.Command, args []string, repo proto.Repository, _ access.Level) error {
			ctx := cmd.Context()
			be := cmds.be

			id, err := strconv.ParseInt(args[1], 10, 64)
			if err != nil {
				return fmt.Errorf("invalid webhook ID: %w", err)
			}

			dels, err := be.ListWebhookDeliveries(ctx, repo, id)
			if err != nil {
				return cmds.clientError(ctx, "list webhook deliveries", err)
			}

			tbl := table.New().Headers("Status", "ID", "Event", "Created At")
			for _, d := range dels {
				status := "❌"
				if d.ResponseStatus >= 200 && d.ResponseStatus < 300 {
					status = "✅"
				}
				tbl = tbl.Row(
					status,
					d.ID.String(),
					d.Event.String(),
					humanize.Time(d.CreatedAt),
				)
			}
			cmd.Println(tbl)
			return nil
		}),
	}

	return cmd
}

func (cmds *Commands) webhookDeliveriesRedeliverCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "redeliver REPOSITORY WEBHOOK_ID DELIVERY_ID",
		Short: "Redeliver a webhook delivery",
		Args:  cobra.ExactArgs(3),
		RunE: cmds.withRepo(access.AdminAccess, func(cmd *cobra.Command, args []string, repo proto.Repository, _ access.Level) error {
			ctx := cmd.Context()
			be := cmds.be

			id, err := strconv.ParseInt(args[1], 10, 64)
			if err != nil {
				return fmt.Errorf("invalid webhook ID: %w", err)
			}

			delID, err := uuid.Parse(args[2])
			if err != nil {
				return fmt.Errorf("invalid delivery ID: %w", err)
			}

			return cmds.clientError(ctx, "redeliver webhook delivery", be.RedeliverWebhookDelivery(ctx, repo, id, delID))
		}),
	}

	return cmd
}

func (cmds *Commands) webhookDeliveriesGetCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "get REPOSITORY WEBHOOK_ID DELIVERY_ID",
		Short: "Get a webhook delivery",
		Args:  cobra.ExactArgs(3),
		RunE: cmds.withRepo(access.AdminAccess, func(cmd *cobra.Command, args []string, repo proto.Repository, _ access.Level) error {
			ctx := cmd.Context()
			be := cmds.be

			id, err := strconv.ParseInt(args[1], 10, 64)
			if err != nil {
				return fmt.Errorf("invalid webhook ID: %w", err)
			}

			delID, err := uuid.Parse(args[2])
			if err != nil {
				return fmt.Errorf("invalid delivery ID: %w", err)
			}

			del, err := be.WebhookDelivery(ctx, repo, id, delID)
			if err != nil {
				return cmds.clientError(ctx, "get webhook delivery", err)
			}

			// The response headers and body come from the receiver, and the
			// request carries repository data, so none of it may reach the
			// admin's terminal as escape sequences.
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "ID: %s\n", del.ID)                                                //nolint:errcheck
			fmt.Fprintf(out, "Event: %s\n", del.Event)                                          //nolint:errcheck
			fmt.Fprintf(out, "Request URL: %s\n", termtext.Sanitize(del.RequestURL))            //nolint:errcheck
			fmt.Fprintf(out, "Request Method: %s\n", termtext.Sanitize(del.RequestMethod))      //nolint:errcheck
			fmt.Fprintf(out, "Request Error: %s\n", termtext.Sanitize(del.RequestError.String)) //nolint:errcheck
			fmt.Fprintf(out, "Request Headers:\n")                                              //nolint:errcheck
			reqHeaders := strings.Split(termtext.Sanitize(del.RequestHeaders), "\n")
			for _, h := range reqHeaders {
				fmt.Fprintf(out, "  %s\n", h) //nolint:errcheck
			}

			fmt.Fprintf(out, "Request Body:\n") //nolint:errcheck
			reqBody := strings.Split(termtext.Sanitize(del.RequestBody), "\n")
			for _, b := range reqBody {
				fmt.Fprintf(out, "  %s\n", b) //nolint:errcheck
			}

			fmt.Fprintf(out, "Response Status: %d\n", del.ResponseStatus) //nolint:errcheck
			fmt.Fprintf(out, "Response Headers:\n")                       //nolint:errcheck
			resHeaders := strings.Split(termtext.Sanitize(del.ResponseHeaders), "\n")
			for _, h := range resHeaders {
				fmt.Fprintf(out, "  %s\n", h) //nolint:errcheck
			}

			fmt.Fprintf(out, "Response Body:\n") //nolint:errcheck
			resBody := strings.Split(termtext.Sanitize(del.ResponseBody), "\n")
			for _, b := range resBody {
				fmt.Fprintf(out, "  %s\n", b) //nolint:errcheck
			}

			return nil
		}),
	}

	return cmd
}
