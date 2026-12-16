package cmd

import (
	"context"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/resources/iam"
	"github.com/Dynatrace/dtctl/internal/stability"
	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

// getUsersCmd retrieves IAM users
var getUsersCmd = newGetUsersCmd()

func newGetUsersCmd() *cobra.Command {
	c := &cobra.Command{
		Use:     "users [uuid]",
		Aliases: []string{"user"},
		Short:   "Get IAM users",
		Long: `Get users from Identity and Access Management.

Examples:
  # List all users
  dtctl get users

  # Get a specific user by UUID
  dtctl get user <user-uuid>

  # Users whose email or name contains "john"
  dtctl get users --search john

  # Output as JSON
  dtctl get users -o json
`,
		Args: maximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := rejectFiltersWithID(cmd, args, "search", "limit"); err != nil {
				return err
			}
			_, c, printer, err := setup(cmdContext(cmd))
			if err != nil {
				return err
			}

			handler := iam.NewHandler(c)

			// Get specific user if UUID provided
			if len(args) > 0 {
				user, err := handler.GetUser(args[0])
				if err != nil {
					return err
				}
				return printer.Print(user)
			}

			// List all users, optionally narrowed by a substring
			search, _ := cmd.Flags().GetString("search")
			chunk := getChunkSize(cmdContext(cmd))
			users, err := fetchList(cmdContext(cmd),
				func(ctx context.Context, start httpclient.Cursor, limit int) (httpclient.PageResult[iam.User], error) {
					return handler.ListUsersPage(ctx, search, nil, chunk, start, limit)
				},
				func() ([]iam.User, error) {
					list, err := handler.ListUsers(search, nil, chunk)
					if err != nil {
						return nil, err
					}
					return list.Results, nil
				})
			if err != nil {
				return err
			}

			return printer.PrintList(users)
		},
	}
	c.Flags().String("search", "", "Show only users whose email or name contains this text")
	stability.MarkStable(c)
	stability.MarkFlagStable(c, "search") // replaces the substring --filter (#847)
	return c
}

// getGroupsCmd retrieves IAM groups
var getGroupsCmd = newGetGroupsCmd()

func newGetGroupsCmd() *cobra.Command {
	c := &cobra.Command{
		Use:     "groups",
		Aliases: []string{"group"},
		Short:   "Get IAM groups",
		Long: `Get groups from Identity and Access Management.

Examples:
  # List all groups
  dtctl get groups

  # Groups whose name contains "admin"
  dtctl get groups --search admin

  # Output as JSON
  dtctl get groups -o json
`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_, c, printer, err := setup(cmdContext(cmd))
			if err != nil {
				return err
			}

			handler := iam.NewHandler(c)

			// List all groups, optionally narrowed by a substring
			search, _ := cmd.Flags().GetString("search")
			chunk := getChunkSize(cmdContext(cmd))
			groups, err := fetchList(cmdContext(cmd),
				func(ctx context.Context, start httpclient.Cursor, limit int) (httpclient.PageResult[iam.Group], error) {
					return handler.ListGroupsPage(ctx, search, nil, chunk, start, limit)
				},
				func() ([]iam.Group, error) {
					list, err := handler.ListGroups(search, nil, chunk)
					if err != nil {
						return nil, err
					}
					return list.Results, nil
				})
			if err != nil {
				return err
			}

			return printer.PrintList(groups)
		},
	}
	c.Flags().String("search", "", "Show only groups whose name contains this text")
	stability.MarkStable(c)
	stability.MarkFlagStable(c, "search") // replaces the substring --filter (#847)
	return c
}

func init() {
	// IAM flags
}

// Declared stable: the invocation and output contract of these commands is
// additive-only. Stable is never implied -- see AGENTS.md "Stability Tiers".
func init() {
}
