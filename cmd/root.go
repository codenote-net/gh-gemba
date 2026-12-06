package cmd

import "github.com/spf13/cobra"

// NewRootCommand creates the gemba command and registers its subcommands.
func NewRootCommand(version string) *cobra.Command {
	command := &cobra.Command{
		Use:           "gemba",
		Short:         "Practical extensions for GitHub CLI workflows",
		Version:       version,
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	command.CompletionOptions.DisableDefaultCmd = true
	command.AddCommand(newActivityCommand(version))
	return command
}
