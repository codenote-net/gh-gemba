package cmd

import "github.com/spf13/cobra"

func newActivityCommand(version string) *cobra.Command {
	command := &cobra.Command{
		Use:   "activity",
		Short: "Work with a user's GitHub activity",
		Args:  cobra.NoArgs,
	}
	command.AddCommand(newActivityCollectCommand(version, newGitHubClient))
	return command
}
