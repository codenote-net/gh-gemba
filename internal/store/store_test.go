package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/codenote-net/gh-gemba/internal/activity"
)

func collectionParams() activity.Params {
	return activity.Params{
		User: "octocat", Enterprise: "acme-inc", Orgs: []string{"acme", "acme-labs"},
		From:  time.Date(2026, 10, 1, 0, 0, 0, 123, time.UTC),
		To:    time.Date(2026, 10, 2, 0, 0, 0, 0, time.UTC),
		Types: []string{"issue", "pr"},
	}
}

func openStore(t *testing.T, out string) *Store {
	t.Helper()
	s, err := Open(out, "github.com", collectionParams())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestRunDirectory(t *testing.T) {
	params := collectionParams()
	first, err := runDir("out", "github.com", params)
	must(t, err)
	params.User = "Octocat"
	params.From = params.From.In(time.FixedZone("UTC+09", 9*60*60))
	params.Orgs = []string{"Acme-Labs", "acme", "acme"}
	params.Types = []string{"pr", "issue"}
	second, err := runDir("out", "GitHub.com", params)
	must(t, err)
	if first != second || filepath.Dir(first) != filepath.Join("out", "github.com", "octocat") {
		t.Fatalf("unexpected run paths %q and %q", first, second)
	}
	params.From = params.From.Add(time.Nanosecond)
	changed, err := runDir("out", "github.com", params)
	must(t, err)
	if changed == first {
		t.Fatal("a different interval reused the same run directory")
	}
	params.User = "../octocat"
	if _, err := runDir("out", "github.com", params); err == nil {
		t.Fatal("path traversal in user was accepted")
	}
}

func TestAtomicWriteKeepsPreviousFileOnFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "activities.jsonl")
	must(t, os.WriteFile(path, []byte("previous\n"), 0o600))
	broken := errors.New("interrupted write")
	err := atomicWrite(path, func(w io.Writer) error {
		if _, err := io.WriteString(w, "partial"); err != nil {
			return err
		}
		return broken
	})
	if !errors.Is(err, broken) {
		t.Fatalf("atomicWrite error = %v", err)
	}
	data, err := os.ReadFile(path)
	must(t, err)
	if string(data) != "previous\n" {
		t.Fatalf("previous output was replaced with %q", data)
	}
	files, err := os.ReadDir(dir)
	must(t, err)
	if len(files) != 1 {
		t.Fatalf("temporary file was left behind: %d files", len(files))
	}
}

func TestResumeAfterSpoolPublication(t *testing.T) {
	out := t.TempDir()
	s := openStore(t, out)
	done := activity.Activity{ID: "issue_opened:one", OccurredAt: collectionParams().From}
	must(t, s.CompleteTask("search:acme/api:done", 2, []activity.Activity{done}))
	failed := activity.Task{ID: "retry", Status: activity.Failed, Requests: 3, Reason: "request failed"}
	must(t, s.SaveTask(failed))
	skipped := activity.Task{ID: "audit", Status: activity.Skipped, Reason: "permission denied"}
	must(t, s.SaveTask(skipped))
	pending := activity.Task{ID: "interrupted", Status: activity.Pending}
	must(t, s.SaveTask(pending))

	orphan := activity.Activity{ID: "issue_opened:orphan", OccurredAt: collectionParams().From}
	must(t, writeJSONL(s.spoolPath(pending.ID), []activity.Activity{orphan}))

	resumed := openStore(t, out)
	for _, expected := range []activity.Task{failed, skipped, pending, {
		ID: "search:acme/api:done", Status: activity.Done, Requests: 2, Items: 1,
	}} {
		if got, ok := resumed.Task(expected.ID); !ok || got != expected {
			t.Fatalf("checkpoint = %+v, want %+v", got, expected)
		}
	}
	entries, err := resumed.ReadSpool("search:acme/api:done")
	must(t, err)
	if len(entries) != 1 || entries[0].ID != done.ID {
		t.Fatalf("completed spool = %+v", entries)
	}
	must(t, resumed.BuildActivities())
	data, err := os.ReadFile(filepath.Join(resumed.Dir(), "activities.jsonl"))
	must(t, err)
	if bytes.Contains(data, []byte(orphan.ID)) {
		t.Fatal("published spool without a done checkpoint was included")
	}
	must(t, resumed.CompleteTask(pending.ID, 1, nil))
	must(t, resumed.BuildActivities())
	must(t, resumed.Reset())
	afterReset := openStore(t, out)
	if _, ok := afterReset.Task(pending.ID); ok {
		t.Fatal("reset left a checkpoint")
	}
	if _, err := os.Stat(afterReset.statePath("spool")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reset left the spool: %v", err)
	}
}

func TestFailedSpoolDoesNotMarkTaskDone(t *testing.T) {
	s := openStore(t, t.TempDir())
	task := activity.Task{ID: "collect", Status: activity.Pending}
	must(t, s.SaveTask(task))
	input := []activity.Activity{{ID: "valid"}, {ID: "invalid", Data: json.RawMessage("{")}}
	if err := s.CompleteTask(task.ID, 1, input); err == nil {
		t.Fatal("expected invalid spool to fail")
	}
	if got, _ := s.Task(task.ID); got != task {
		t.Fatalf("failed spool changed checkpoint to %+v", got)
	}
	if _, err := os.Stat(s.spoolPath(task.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed spool was published: %v", err)
	}
}

func TestBuildActivitiesMergesAndSortsDeterministically(t *testing.T) {
	at := collectionParams().From
	first := activity.Activity{ID: "a", OccurredAt: at.Add(time.Hour), Sources: []string{"source.b", "source.a"}}
	conflicting := first
	conflicting.Actor = "octocat"
	conflicting.Sources = []string{"source.c", "source.b"}
	other := activity.Activity{ID: "b", OccurredAt: first.OccurredAt}
	early := activity.Activity{ID: "z", OccurredAt: at}
	build := func(reverse bool) []byte {
		t.Helper()
		s := openStore(t, t.TempDir())
		one := []activity.Activity{other, first}
		two := []activity.Activity{conflicting, early}
		if reverse {
			slices.Reverse(one)
			slices.Reverse(two)
			must(t, s.CompleteTask("two", 1, two))
			must(t, s.CompleteTask("one", 1, one))
		} else {
			must(t, s.CompleteTask("one", 1, one))
			must(t, s.CompleteTask("two", 1, two))
		}
		must(t, s.BuildActivities())
		data, err := os.ReadFile(filepath.Join(s.Dir(), "activities.jsonl"))
		must(t, err)
		return data
	}
	normal, reversed := build(false), build(true)
	if !bytes.Equal(normal, reversed) {
		t.Fatalf("reordered inputs changed output:\n%s\n%s", normal, reversed)
	}
	var entries []activity.Activity
	decoder := json.NewDecoder(bytes.NewReader(normal))
	for range 3 {
		var entry activity.Activity
		must(t, decoder.Decode(&entry))
		entries = append(entries, entry)
	}
	if err := decoder.Decode(&other); !errors.Is(err, io.EOF) {
		t.Fatalf("extra output: %v", err)
	}
	if entries[0].ID != "z" || entries[1].ID != "a" || entries[2].ID != "b" {
		t.Fatalf("unexpected activity order: %+v", entries)
	}
	if !slices.Equal(entries[1].Sources, []string{"source.a", "source.b", "source.c"}) {
		t.Fatalf("sources = %v", entries[1].Sources)
	}
}
