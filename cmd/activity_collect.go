package cmd

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/codenote-net/gh-gemba/internal/activity"
	"github.com/spf13/cobra"
)

func newActivityCollectCommand(version string, newClient apiFactory) *cobra.Command {
	var user, from, to, out, enterprise string
	var repos, orgs, types []string
	var force, verbose, dryRun, strict, auditIncludeWorkflows bool

	command := &cobra.Command{
		Use:   "collect",
		Short: "Collect GitHub activity by a user",
		Args:  cobra.NoArgs,
		PreRunE: func(cmd *cobra.Command, _ []string) error {
			flags := cmd.Flags()
			for _, name := range []string{"raw", "body-max-bytes"} {
				if flags.Changed(name) {
					return fmt.Errorf("--%s is not supported yet", name)
				}
			}
			if flags.Changed("enterprise") && enterprise == "" {
				return errors.New("--enterprise requires an enterprise slug")
			}
			if flags.Changed("types") && len(types) == 0 {
				return errors.New("--types requires at least one activity type")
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
			params, tasks, err := activity.Plan(activity.Params{
				User: user, From: start, To: end, Repos: repos, Orgs: orgs, Enterprise: enterprise, Types: types,
				AuditIncludeWorkflows: auditIncludeWorkflows,
			})
			if err != nil {
				return err
			}
			if dryRun {
				return printCollectionPlan(cmd, params, tasks)
			}
			return runCollectionTasks(cmd, version, out, params, tasks, force, verbose, strict, newClient)
		},
	}

	flags := command.Flags()
	flags.StringVar(&user, "user", "", "GitHub login of the user to collect activity for")
	flags.StringVar(&from, "from", "", "Inclusive start (YYYY-MM-DD in UTC or RFC3339)")
	flags.StringVar(&to, "to", "", "Exclusive end (YYYY-MM-DD in UTC or RFC3339)")
	flags.StringArrayVar(&repos, "repo", nil, "Repository in owner/repo format (repeatable)")
	flags.StringSliceVar(&types, "types", activity.SupportedTypes(), "Activity types to collect (comma-separated)")
	flags.StringVar(&out, "out", "./gh-gemba-out", "Output directory")
	flags.BoolVar(&force, "force", false, "Discard checkpoints and collect again")
	flags.BoolVar(&verbose, "verbose", false, "Show additional task progress")
	flags.StringVar(&enterprise, "enterprise", "", "Enterprise slug")
	flags.StringArrayVar(&orgs, "org", nil, "Organization login (repeatable)")
	flags.BoolVar(&auditIncludeWorkflows, "audit-include-workflows", false, "Include workflows.* audit events")
	flags.Bool("raw", false, "Raw API responses (not supported yet)")
	flags.BoolVar(&dryRun, "dry-run", false, "Show tasks and estimated minimum requests without fetching data")
	flags.BoolVar(&strict, "strict", false, "Exit 3 if a source is skipped, partial due to missing SSO, or fails")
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

func printCollectionPlan(cmd *cobra.Command, params activity.Params, tasks []activity.SearchTask) error {
	total := 0
	if params.Enterprise != "" {
		if _, err := fmt.Fprintf(cmd.OutOrStdout(), "enterprise:%s will be expanded into organizations at run time (estimated minimum 1 discovery request; expanded tasks are not included below).\n", params.Enterprise); err != nil {
			return err
		}
		total++
	}
	for _, task := range tasks {
		minimum := task.MinimumRequests()
		if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s %s [%s, %s): estimated minimum %d request(s)\n",
			task.Type, task.Scope(), task.From.Format(time.RFC3339Nano), task.To.Format(time.RFC3339Nano), minimum); err != nil {
			return err
		}
		total += minimum
	}
	output := "Output files: manifest.json, activities.jsonl, index.jsonl, SCHEMA.md"
	if slices.Contains(params.Types, "audit") {
		workflows := "excluded"
		if params.AuditIncludeWorkflows {
			workflows = "included"
		}
		output += ", audit.jsonl (workflows.* " + workflows + ")"
	}
	if _, err := fmt.Fprintln(cmd.OutOrStdout(), output); err != nil {
		return err
	}
	_, err := fmt.Fprintf(cmd.OutOrStdout(), "Total estimated minimum without shared results: %d request(s). Actual counts depend on results, pagination, overlap, retries, and checkpoints.\n", total)
	return err
}
