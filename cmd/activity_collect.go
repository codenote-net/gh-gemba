package cmd

import (
	"errors"
	"fmt"
	"time"

	"github.com/codenote-net/gh-gemba/internal/activity"
	"github.com/spf13/cobra"
)

func newActivityCollectCommand(version string, newClient apiFactory) *cobra.Command {
	var user, from, to, out string
	var repos, types []string
	var force, verbose bool

	command := &cobra.Command{
		Use:   "collect",
		Short: "Collect pull requests and issues authored by a GitHub user",
		Args:  cobra.NoArgs,
		PreRunE: func(cmd *cobra.Command, _ []string) error {
			flags := cmd.Flags()
			for _, name := range []string{"enterprise", "org", "dry-run", "raw", "body-max-bytes", "strict"} {
				if flags.Changed(name) {
					return fmt.Errorf("--%s is not supported yet", name)
				}
			}
			if flags.Changed("types") && len(types) == 0 {
				return errors.New("--types requires pr or issue")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			start, err := parseTimeFlag("from", from)
			if err != nil {
				return err
			}
			end, err := parseTimeFlag("to", to)
			if err != nil {
				return err
			}
			params, tasks, err := activity.PlanAuthored(activity.Params{
				User: user, From: start, To: end, Repos: repos, Types: types,
			})
			if err != nil {
				return err
			}
			return runAuthoredCollection(cmd, version, out, params, tasks, force, verbose, newClient)
		},
	}

	flags := command.Flags()
	flags.StringVar(&user, "user", "", "GitHub login of the user to collect activity for")
	flags.StringVar(&from, "from", "", "Inclusive start (YYYY-MM-DD in UTC or RFC3339)")
	flags.StringVar(&to, "to", "", "Exclusive end (YYYY-MM-DD in UTC or RFC3339)")
	flags.StringArrayVar(&repos, "repo", nil, "Repository in owner/repo format (repeatable)")
	flags.StringSliceVar(&types, "types", []string{"pr", "issue"}, "Activity types to collect (comma-separated)")
	flags.StringVar(&out, "out", "./gh-gemba-out", "Output directory")
	flags.BoolVar(&force, "force", false, "Discard checkpoints and collect again")
	flags.BoolVar(&verbose, "verbose", false, "Show additional task progress")
	flags.String("enterprise", "", "Enterprise scope (not supported yet)")
	flags.StringArray("org", nil, "Organization scope (not supported yet)")
	flags.Bool("raw", false, "Raw API responses (not supported yet)")
	flags.Bool("dry-run", false, "Task preview (not supported yet)")
	flags.Bool("strict", false, "Strict completion (not supported yet)")
	flags.Int("body-max-bytes", 0, "Body truncation (not supported yet)")

	// These flags are registered above.
	_ = command.MarkFlagRequired("user")
	_ = command.MarkFlagRequired("from")
	_ = command.MarkFlagRequired("to")
	return command
}

func parseTimeFlag(name, value string) (time.Time, error) {
	for _, layout := range []string{time.DateOnly, time.RFC3339} {
		parsed, err := time.Parse(layout, value)
		if err == nil {
			return parsed.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("--%s must be a date (YYYY-MM-DD) or an RFC3339 timestamp, got %q", name, value)
}
