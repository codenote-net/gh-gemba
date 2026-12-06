package cmd

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

func newActivityCollectCommand() *cobra.Command {
	var user, from, to, enterprise string
	var orgs, repos []string

	command := &cobra.Command{
		Use:   "collect",
		Short: "Collect GitHub activity for a user (under development)",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			if strings.TrimSpace(user) == "" {
				return errors.New("--user requires a GitHub login")
			}
			hasValue := func(scope string) bool { return strings.TrimSpace(scope) != "" }
			if !hasValue(enterprise) && !slices.ContainsFunc(orgs, hasValue) && !slices.ContainsFunc(repos, hasValue) {
				return errors.New("at least one scope is required: --enterprise, --org, or --repo")
			}
			if err := validateInterval(from, to); err != nil {
				return err
			}
			return errors.New("activity collection is not implemented yet")
		},
	}

	flags := command.Flags()
	flags.StringVar(&user, "user", "", "GitHub login of the user to collect activity for")
	flags.StringVar(&from, "from", "", "Inclusive start (YYYY-MM-DD in UTC or RFC3339)")
	flags.StringVar(&to, "to", "", "Exclusive end (YYYY-MM-DD in UTC or RFC3339)")
	flags.StringVar(&enterprise, "enterprise", "", "Enterprise slug")
	flags.StringArrayVar(&orgs, "org", nil, "Organization login (repeatable)")
	flags.StringArrayVar(&repos, "repo", nil, "Repository in owner/repo format (repeatable)")
	flags.StringSlice("types", []string{"pr", "issue", "review", "comment", "commit", "discussion", "audit"}, "Activity types to collect (comma-separated)")
	flags.String("out", "./gh-gemba-out", "Output directory")
	flags.Bool("raw", false, "Save raw API responses")
	flags.Bool("force", false, "Discard checkpoints and collect again")
	flags.Bool("dry-run", false, "Show planned tasks and estimated request counts")
	flags.Bool("strict", false, "Exit with an error if any source is skipped or any task fails")
	flags.Int("body-max-bytes", 0, "Maximum body length in bytes (0 means unlimited)")
	flags.Bool("verbose", false, "Show detailed progress")

	// These flags are registered above.
	_ = command.MarkFlagRequired("user")
	_ = command.MarkFlagRequired("from")
	_ = command.MarkFlagRequired("to")
	return command
}

func validateInterval(from, to string) error {
	start, err := parseTimeFlag("from", from)
	if err != nil {
		return err
	}
	end, err := parseTimeFlag("to", to)
	if err != nil {
		return err
	}
	if !start.Before(end) {
		return errors.New("--from must be earlier than --to")
	}
	return nil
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
