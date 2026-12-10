package cmd

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/codenote-net/gh-gemba/internal/activity"
	"github.com/codenote-net/gh-gemba/internal/activity/collect"
	"github.com/codenote-net/gh-gemba/internal/ghclient"
	"github.com/codenote-net/gh-gemba/internal/store"
	"github.com/spf13/cobra"
)

//go:embed SCHEMA.md
var activitySchema string

type apiFactory func(io.Writer) (*ghclient.Client, error)

func newGitHubClient(stderr io.Writer) (*ghclient.Client, error) {
	config := ghclient.DefaultConfig()
	config.WaitLog = stderr
	return ghclient.New(config)
}

type incompleteRun struct{ error }

func (e incompleteRun) Unwrap() error { return e.error }

type strictRun struct{ error }

func (e strictRun) Unwrap() error { return e.error }

// ExitCode maps command errors to process exit status.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	var strict strictRun
	if errors.As(err, &strict) {
		return 3
	}
	var incomplete incompleteRun
	if errors.As(err, &incomplete) {
		return 2
	}
	return 1
}

func runCollectionTasks(cmd *cobra.Command, version, out string, params activity.Params, tasks []activity.SearchTask, force, verbose, strict bool, openClient apiFactory) error {
	started := time.Now().UTC()
	checkpoints, err := store.Open(out, "github.com", params)
	if err != nil {
		return err
	}
	ctx, stderr := cmd.Context(), cmd.ErrOrStderr()
	var client *ghclient.Client
	getClient := func() (*ghclient.Client, error) {
		if client != nil {
			return client, nil
		}
		opened, err := openClient(stderr)
		if err == nil {
			client = opened
		}
		return opened, err
	}
	if force && ctx.Err() == nil {
		if _, err := getClient(); err != nil {
			return err
		}
		if err := checkpoints.Reset(); err != nil {
			return fmt.Errorf("reset collection state: %w", err)
		}
	}
	var expansion *activity.EnterpriseExpansion
	var expansionSkip *activity.SkippedSource
	var expansionErr error
	if params.Enterprise != "" {
		expansion, expansionSkip, expansionErr = resolveEnterprise(ctx, params, checkpoints, getClient, stderr)
		if expansionErr != nil && expansionSkip == nil {
			return expansionErr
		}
		var expanded []string
		if expansion != nil {
			expanded = expansion.Organizations
		}
		tasks = activity.Tasks(params, expanded)
	}
	needsClient := slices.ContainsFunc(tasks, func(task activity.SearchTask) bool {
		saved, _ := checkpoints.Task(task.ID)
		return saved.Status != activity.Done
	})
	if needsClient && ctx.Err() == nil {
		if _, err := getClient(); err != nil {
			return err
		}
	}

	collector := collect.New(client, params.Types, started)
	var stopped error
	for _, task := range tasks {
		if ctx.Err() != nil {
			break
		}
		saved, _ := checkpoints.Task(task.ID)
		if saved.Status == activity.Done {
			_, _ = fmt.Fprintf(stderr, "Already done: %s\n", task.ID)
			if client != nil && (task.Type == "pr" || task.Type == "issue") {
				events, err := checkpoints.ReadSpool(task.ID)
				if err != nil {
					stopped = incompleteRun{err}
					break
				}
				collector.RememberOpened(events)
			}
			continue
		}
		_, _ = fmt.Fprintf(stderr, "Collecting %s in %s (%s)\n", task.Type, task.Scope(), task.ID)
		if stopped = runSearchTask(ctx, client, collector, checkpoints, task, saved.Requests, stderr); stopped != nil {
			break
		}
		if verbose {
			saved, _ = checkpoints.Task(task.ID)
			_, _ = fmt.Fprintf(stderr, "%s: %s (%d requests, %d items)\n", task.ID, saved.Status, saved.Requests, saved.Items)
		}
	}
	manifest := activity.Manifest{
		SchemaVersion: 1, ToolVersion: version, Params: params, StartedAt: started, FinishedAt: time.Now().UTC(),
		Status: "complete", Tasks: []activity.Task{}, Skipped: []activity.SkippedSource{},
		Caveats: []string{"GitHub search indexing and repository visibility can affect coverage."},
	}
	if client != nil {
		stats := client.Stats()
		manifest.RateLimit = activity.RateLimit{
			RESTRemaining: stats.CoreRemaining, SearchRemaining: stats.SearchRemaining, GraphQLRemaining: stats.GraphQLRemaining,
			AuditRemaining: stats.AuditRemaining, RequestsByBucket: stats.RequestsByBucket, WaitedSeconds: stats.Waited.Seconds(),
		}
	}
	if expansion != nil {
		manifest.ExpandedOrganizations = expansion.Organizations
		if expansion.PartialSSO {
			manifest.Caveats = append(manifest.Caveats, "Enterprise expansion may be partial due to missing GitHub SSO authorization.")
		}
	}
	if expansionSkip != nil {
		manifest.Skipped = append(manifest.Skipped, *expansionSkip)
	}
	if slices.Contains(params.Types, "audit") {
		manifest.Caveats = append(manifest.Caveats,
			"Git events are outside the audit collection scope.",
			"Pull requests, issues, and comments in deleted or inaccessible repositories may appear only in audit events because GitHub search cannot retrieve them. Audit counts such as pull_request.create can exceed pr_opened.")
		if !params.AuditIncludeWorkflows {
			manifest.Caveats = append(manifest.Caveats, "GitHub filters out workflows.* audit events. The number excluded is unavailable.")
		}
		if !slices.ContainsFunc(tasks, func(task activity.SearchTask) bool { return task.Type == "audit" }) {
			manifest.Caveats = append(manifest.Caveats, "Audit logs require an available enterprise or organization scope. Repository scopes do not provide audit logs.")
		}
	}
	if slices.Contains(params.Types, "commit") {
		manifest.Caveats = append(manifest.Caveats,
			"Commits reachable only from non-default branches can be missed if they are absent from the pull requests found by candidate search.",
			"Commits whose author email is not linked to the GitHub account can be missed.",
			"Squash and rebase merges can produce different SHAs for the same work. Check merge_pr_number and merge_pr_commits_in_output before counting commit rows. Unlinked commits may still overlap.")
	}
	if slices.Contains(params.Types, "review") || slices.Contains(params.Types, "comment") {
		manifest.Caveats = append(manifest.Caveats, "Reviews and comments depend on GitHub candidate search coverage.")
	}
	failed := stopped != nil
	for _, task := range tasks {
		entry, ok := checkpoints.Task(task.ID)
		if !ok {
			entry = activity.Task{ID: task.ID, Status: activity.Pending}
		}
		manifest.Tasks = append(manifest.Tasks, entry)
		if entry.PartialSSO {
			manifest.Caveats = append(manifest.Caveats, entry.ID+": results may be partial due to missing GitHub SSO authorization.")
		}
		switch entry.Status {
		case activity.Skipped:
			manifest.Skipped = append(manifest.Skipped, activity.SkippedSource{Source: entry.ID, Reason: entry.Reason, Hint: entry.Hint})
		case activity.Failed:
			failed = true
			manifest.Caveats = append(manifest.Caveats, entry.ID+": "+entry.Reason)
		case activity.Done:
			if entry.Reason != "" {
				manifest.Caveats = append(manifest.Caveats, entry.Reason)
			}
		}
	}
	switch {
	case ctx.Err() != nil:
		manifest.Status = "interrupted"
		stopped = incompleteRun{fmt.Errorf("collection interrupted: %w", ctx.Err())}
	case failed:
		manifest.Status = "failed"
		if stopped == nil {
			stopped = incompleteRun{errors.New("one or more collection tasks failed; rerun to resume")}
		}
	}
	if !force && client == nil && manifest.Status == "complete" {
		// Re-publishing an already completed collection keeps its acquisition metadata.
		previous, err := checkpoints.ReadManifest()
		if err == nil && previous.Status == "complete" && slices.Equal(previous.Tasks, manifest.Tasks) {
			manifest.StartedAt, manifest.FinishedAt, manifest.RateLimit = previous.StartedAt, previous.FinishedAt, previous.RateLimit
			if previous.ToolVersion != "" {
				manifest.ToolVersion = previous.ToolVersion
			}
		}
	}
	if err := checkpoints.WriteOutputs(manifest, activitySchema); err != nil {
		return incompleteRun{errors.Join(stopped, err)}
	}
	if _, err := fmt.Fprintln(cmd.OutOrStdout(), checkpoints.Dir()); err != nil {
		return incompleteRun{errors.Join(stopped, err)}
	}
	if !strict || manifest.Status == "interrupted" || isUnauthorized(stopped) {
		return stopped
	}
	if isUnauthorized(expansionErr) {
		return expansionErr
	}
	if manifest.Status == "failed" {
		return strictRun{stopped}
	}
	if len(manifest.Skipped) > 0 {
		first := manifest.Skipped[0]
		return strictRun{fmt.Errorf("skipped %s: %s", first.Source, first.Reason)}
	}
	partialSource := ""
	if i := slices.IndexFunc(manifest.Tasks, func(task activity.Task) bool { return task.PartialSSO }); i >= 0 {
		partialSource = manifest.Tasks[i].ID
	} else if expansion != nil && expansion.PartialSSO {
		partialSource = "enterprise expansion: " + params.Enterprise
	}
	if partialSource != "" {
		err := fmt.Errorf("%s: partial results due to missing GitHub SSO authorization", partialSource)
		_, _ = fmt.Fprintf(stderr, "Warning: %s\n", err)
		return strictRun{err}
	}
	return nil
}

func runSearchTask(ctx context.Context, client *ghclient.Client, collector *collect.Collector, checkpoints *store.Store, task activity.SearchTask, previousRequests int, stderr io.Writer) error {
	entry := activity.Task{ID: task.ID, Status: activity.Pending, Requests: previousRequests}
	if err := checkpoints.SaveTask(entry); err != nil {
		return incompleteRun{err}
	}
	before := client.Stats()
	events, err := collector.Run(ctx, task)
	after := client.Stats()
	entry.Requests += after.Requests - before.Requests
	entry.PartialSSO = after.PartialSSO > before.PartialSSO
	if ctx.Err() != nil {
		err = errors.New("collection interrupted")
	}
	var gap *collect.CoverageGap
	if err == nil || errors.As(err, &gap) {
		if gap != nil {
			entry.Reason = gap.Reason
			_, _ = fmt.Fprintf(stderr, "%s: %s\n", entry.ID, entry.Reason)
		}
		if err := checkpoints.FinishTask(entry, events); err != nil {
			return incompleteRun{err}
		}
		return nil
	}

	entry.Status, entry.Reason = activity.Failed, err.Error()
	var skip *ghclient.SkipError
	if errors.As(err, &skip) {
		entry.Status = activity.Skipped
		hint := ""
		if task.Type == "audit" {
			role := "organization owner"
			if task.Enterprise != "" {
				role = "enterprise owner"
			}
			hint = "Use a credential with the " + role + " role and read:audit_log. For GitHub CLI OAuth, run gh auth refresh -s read:audit_log."
		}
		entry.Hint = ssoHint(err, hint)
	}
	if saveErr := checkpoints.SaveTask(entry); saveErr != nil {
		return incompleteRun{errors.Join(err, saveErr)}
	}
	_, _ = fmt.Fprintf(stderr, "Warning: %s: %s: %s\n", entry.ID, entry.Status, entry.Reason)
	if entry.Hint != "" {
		_, _ = fmt.Fprintln(stderr, entry.Hint)
	}
	if isUnauthorized(err) {
		return err
	}
	return nil
}

func isUnauthorized(err error) bool {
	var failure *ghclient.HTTPError
	return errors.As(err, &failure) && failure.StatusCode == http.StatusUnauthorized
}
