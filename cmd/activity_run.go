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

func runAuthoredCollection(cmd *cobra.Command, version, out string, params activity.Params, tasks []activity.SearchTask, force, verbose bool, openClient apiFactory) error {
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

	var stopped error
	for _, task := range tasks {
		if ctx.Err() != nil {
			break
		}
		saved, _ := checkpoints.Task(task.ID)
		if saved.Status == activity.Done {
			_, _ = fmt.Fprintf(stderr, "Already done: %s\n", task.ID)
			continue
		}
		_, _ = fmt.Fprintf(stderr, "Collecting %s in %s (%s)\n", task.Type, task.Repo, task.ID)
		if stopped = runSearchTask(ctx, client, checkpoints, task, saved.Requests, stderr); stopped != nil {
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
			RESTRemaining: stats.CoreRemaining, GraphQLRemaining: stats.GraphQLRemaining, WaitedSeconds: stats.Waited.Seconds(),
		}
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

func runSearchTask(ctx context.Context, client *ghclient.Client, checkpoints *store.Store, task activity.SearchTask, previousRequests int, stderr io.Writer) error {
	entry := activity.Task{ID: task.ID, Status: activity.Pending, Requests: previousRequests}
	if err := checkpoints.SaveTask(entry); err != nil {
		return incompleteRun{err}
	}
	before := client.Stats().Requests
	events, err := collect.Authored(ctx, client, task)
	entry.Requests += client.Stats().Requests - before
	if ctx.Err() != nil {
		err = errors.New("collection interrupted")
	}
	if err == nil {
		if err := checkpoints.CompleteTask(entry.ID, entry.Requests, events); err != nil {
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
