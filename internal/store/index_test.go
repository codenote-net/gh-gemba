package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/codenote-net/gh-gemba/internal/activity"
)

func TestIndexGoldenAndOutputStatistics(t *testing.T) {
	at := collectionParams().From.UTC()
	subject := &activity.Subject{Kind: "pull_request", Number: 8, Title: "Example", Author: "octocat", State: "OPEN"}
	entries := []activity.Activity{
		{ID: "pr_opened:a", Type: "pr_opened", Subject: subject, Data: json.RawMessage(`{"body":"秘密🙂","state":"OPEN","is_draft":false,"merged_at":null,"closed_at":null,"additions":4,"deletions":0,"changed_files":1,"commits_count":1,"reviews_count":2,"comments_count":3,"labels":["example"],"files":[{"path":"omitted.txt"}]}`)},
		{ID: "issue_opened:b", Type: "issue_opened", Data: json.RawMessage(`{"body":"omit","state":"OPEN","closed_at":null,"comments_count":0,"labels":[]}`)},
		{ID: "pr_review:c", Type: "pr_review", Subject: subject, Data: json.RawMessage(`{"body":"omit","state":"APPROVED","submitted_at":"omitted"}`)},
		{ID: "pr_review_comment:d", Type: "pr_review_comment", Subject: subject, Data: json.RawMessage(`{"body":"omit","path":"visible.txt","line":1,"review_id":2}`)},
		{ID: "issue_comment:e", Type: "issue_comment", Subject: subject, Data: json.RawMessage(`{"body":"omit"}`)},
		{ID: "commit:acme/api@x", Type: "commit", Sources: []string{"graphql.pull_request.commits"}, Data: json.RawMessage(`{"sha":"x","message":"Branch work\r\nomitted","additions":1,"deletions":2,"pr_number":8}`)},
		{ID: "commit:acme/api@y", Type: "commit", Sources: []string{"rest.repository.commits"}, Data: json.RawMessage(`{"sha":"y","message":"Landing\nomitted","additions":1,"deletions":2,"merge_pr_number":8}`)},
		{ID: "commit:acme/api@z", Type: "commit", Sources: []string{"rest.repository.commits"}, Data: json.RawMessage(`{"sha":"z","message":"Other landing","additions":0,"deletions":0,"merge_pr_number":9}`)},
		{ID: "audit:event", Type: "audit", Data: json.RawMessage(`{"action":"issues.open","extra":"omitted"}`)},
		{ID: "audit:earliest", Type: "audit", Data: json.RawMessage(`{"action":"issues.open"}`)},
		{ID: "audit:another", Type: "audit", Data: json.RawMessage(`{"action":"issues.open"}`)},
		{ID: "discussion_opened:f", Type: "discussion_opened", Data: json.RawMessage(`{"title":"Example","body":"omit","category":"Ideas","has_answer":true,"comments_count":3}`)},
		{ID: "discussion_comment:g", Type: "discussion_comment", Data: json.RawMessage(`{"body":"omit","is_reply":true,"is_answer":false}`)},
	}
	for i := range entries {
		entries[i].OccurredAt, entries[i].Repo, entries[i].URL = at, "acme/api", "https://github.com/acme/api"
		// The PR commit can come from an older checkpoint with lowercase spelling.
		if entries[i].ID == "commit:acme/api@y" || entries[i].ID == "commit:acme/api@z" {
			entries[i].Repo = "Acme/API"
		}
		if entries[i].ID == "audit:earliest" {
			entries[i].OccurredAt = at.Add(-time.Second)
		}
	}
	build := func(records []activity.Activity) ([]byte, []byte, []byte, []byte) {
		t.Helper()
		s := openStore(t, t.TempDir())
		must(t, s.CompleteTask("first", 0, records[:4]))
		must(t, s.CompleteTask("second", 0, records[4:]))
		must(t, s.WriteOutputs(activity.Manifest{SchemaVersion: 1, Params: activity.Params{Types: []string{"audit"}}}, "# Schema\n"))
		read := func(name string) []byte {
			t.Helper()
			data, err := os.ReadFile(filepath.Join(s.Dir(), name))
			must(t, err)
			return data
		}
		var manifest activity.Manifest
		must(t, json.Unmarshal(read("manifest.json"), &manifest))
		for name, count := range map[string]int{"index.jsonl": len(entries) - 3, "activities.jsonl": len(entries) - 3, "audit.jsonl": 3, "SCHEMA.md": 0, "manifest.json": 1} {
			if got := manifest.Files[name]; got.Records != count || got.Bytes != int64(len(read(name))) {
				t.Errorf("%s statistics = %+v", name, got)
			}
		}
		return read("activities.jsonl"), read("index.jsonl"), read("audit.jsonl"), read("manifest.json")
	}
	full, got, audit, manifest := build(entries)
	if bytes.Contains(full, []byte("audit:event")) {
		t.Fatal("unexpected audit record routing")
	}
	want, err := os.ReadFile("testdata/index.golden")
	must(t, err)
	if !bytes.Equal(got, want) {
		t.Fatalf("index:\n%s\nwant:\n%s", got, want)
	}
	id := func(row []byte) string {
		t.Helper()
		var item struct{ ID string }
		must(t, json.Unmarshal(row, &item))
		return item.ID
	}
	auditRows := bytes.Split(bytes.TrimSpace(audit), []byte{'\n'})
	for i, wantID := range []string{"audit:earliest", "audit:another", "audit:event"} {
		if id(auditRows[i]) != wantID {
			t.Fatalf("unexpected audit ID on line %d", i+1)
		}
	}
	rows := bytes.Split(bytes.TrimSpace(got), []byte{'\n'})
	for i, line := range bytes.Split(bytes.TrimSpace(full), []byte{'\n'}) {
		if id(rows[i]) != id(line) {
			t.Fatalf("different IDs at line %d", i+1)
		}
	}
	slices.Reverse(entries)
	reversedFull, reversedIndex, reversedAudit, reversedManifest := build(entries)
	if !bytes.Equal(full, reversedFull) || !bytes.Equal(got, reversedIndex) || !bytes.Equal(audit, reversedAudit) || !bytes.Equal(manifest, reversedManifest) {
		t.Fatal("reordering input changed output")
	}
}

func TestOpenDoesNotResumeLegacyCollectionHash(t *testing.T) {
	out := t.TempDir()
	params := collectionParams()
	params.Orgs, params.Repos = canonicalNames(params.Orgs), canonicalNames(params.Repos)
	params.Types = sortedSet(params.Types)
	data, err := json.Marshal(params)
	must(t, err)
	// The old collection parameters predate the workflow inclusion flag.
	oldParams := bytes.Replace(data, []byte(`,"audit_include_workflows":false`), nil, 1)
	oldHash := sha256.Sum256(append([]byte("enterprise-activity-v3\x00"), oldParams...))
	const stamp = "20060102T150405Z"
	window := fmt.Sprintf("%s_%s_%x", params.From.Format(stamp), params.To.Format(stamp), oldHash[:12])
	old := &Store{dir: filepath.Join(out, "github.com", params.User, window), tasks: make(map[string]activity.Task)}
	must(t, old.CompleteTask("already-finished", 1, nil))

	current := openStore(t, out)
	if _, ok := current.Task("already-finished"); ok || current.Dir() == old.Dir() {
		t.Fatal("current collection reused legacy state")
	}
	must(t, current.CompleteTask("current", 1, nil))
	if task, ok := openStore(t, out).Task("current"); !ok || task.Status != activity.Done {
		t.Fatal("current checkpoints did not resume")
	}
}
