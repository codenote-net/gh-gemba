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

// ExitCode maps command errors to process exit status.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	var incomplete incompleteRun
	if errors.As(err, &incomplete) {
		return 2
	}
	return 1
}

func runCollectionTasks(cmd *cobra.Command, version, out string, params activity.Params, tasks []activity.SearchTask, force, verbose bool, openClient apiFactory) error {
	started := time.Now().UTC()
	checkpoints, err := store.Open(out, "github.com", params)
	if err != nil {
		return err
	}
	ctx, stderr := cmd.Context(), cmd.ErrOrStderr()
	var client *ghclient.Client
	needsClient := force || slices.ContainsFunc(tasks, func(task activity.SearchTask) bool {
		saved, _ := checkpoints.Task(task.ID)
		return saved.Status != activity.Done
	})
	if needsClient && ctx.Err() == nil {
		client, err = openClient(stderr)
		if err != nil {
			return err
		}
		if force {
			if err := checkpoints.Reset(); err != nil {
				return fmt.Errorf("reset collection state: %w", err)
			}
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
		Status: "complete", Skipped: []activity.SkippedSource{},
		Caveats: []string{"GitHub search indexing and repository visibility can affect coverage."},
	}
	if client != nil {
		stats := client.Stats()
		manifest.RateLimit = activity.RateLimit{
			RESTRemaining: stats.CoreRemaining, SearchRemaining: stats.SearchRemaining, GraphQLRemaining: stats.GraphQLRemaining, WaitedSeconds: stats.Waited.Seconds(),
		}
	}
	if slices.Contains(params.Types, "commit") {
		manifest.Caveats = append(manifest.Caveats,
			"Commits on non-default branches without a pull request can be missed.",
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
		switch entry.Status {
		case activity.Skipped:
			manifest.Skipped = append(manifest.Skipped, activity.SkippedSource{Source: entry.ID, Reason: entry.Reason})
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
	if err := checkpoints.WriteOutputs(manifest, activitySchema); err != nil {
		return incompleteRun{errors.Join(stopped, err)}
	}
	if _, err := fmt.Fprintln(cmd.OutOrStdout(), checkpoints.Dir()); err != nil {
		return incompleteRun{errors.Join(stopped, err)}
	}
	return stopped
}

func runSearchTask(ctx context.Context, client *ghclient.Client, collector *collect.Collector, checkpoints *store.Store, task activity.SearchTask, previousRequests int, stderr io.Writer) error {
	entry := activity.Task{ID: task.ID, Status: activity.Pending, Requests: previousRequests}
	if err := checkpoints.SaveTask(entry); err != nil {
		return incompleteRun{err}
	}
	before := client.Stats().Requests
	events, err := collector.Run(ctx, task)
	entry.Requests += client.Stats().Requests - before
	if ctx.Err() != nil {
		err = errors.New("collection interrupted")
	}
	var gap *collect.CoverageGap
	if err == nil || errors.As(err, &gap) {
		if gap != nil {
			entry.Reason = gap.Reason
			_, _ = fmt.Fprintf(stderr, "%s: %s\n", entry.ID, entry.Reason)
		}
		if err := checkpoints.CompleteTaskWithNote(entry.ID, entry.Requests, events, entry.Reason); err != nil {
			return incompleteRun{err}
		}
		return nil
	}

	entry.Status, entry.Reason = activity.Failed, err.Error()
	var skip *ghclient.SkipError
	if errors.As(err, &skip) {
		entry.Status = activity.Skipped
	}
	if saveErr := checkpoints.SaveTask(entry); saveErr != nil {
		return incompleteRun{errors.Join(err, saveErr)}
	}
	_, _ = fmt.Fprintf(stderr, "%s: %s: %s\n", entry.ID, entry.Status, entry.Reason)
	var failure *ghclient.HTTPError
	if errors.As(err, &failure) && failure.StatusCode == http.StatusUnauthorized {
		return err
	}
	return nil
}
