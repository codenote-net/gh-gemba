package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/codenote-net/gh-gemba/internal/activity"
)

func TestWriteOutputsCountsUniqueActivities(t *testing.T) {
	s := openStore(t, t.TempDir())
	entry := activity.Activity{ID: "issue_opened:sample", Type: "issue_opened", OccurredAt: collectionParams().From}
	must(t, s.CompleteTask("one", 1, []activity.Activity{entry}))
	must(t, s.CompleteTask("two", 2, []activity.Activity{entry}))
	const schema = "# Activity schema\n"
	must(t, s.WriteOutputs(activity.Manifest{SchemaVersion: 1, Status: "complete",
		Params: activity.Params{Types: []string{"issue", "comment"}}}, schema))
	raw, err := os.ReadFile(filepath.Join(s.Dir(), "manifest.json"))
	must(t, err)
	var manifest activity.Manifest
	must(t, json.Unmarshal(raw, &manifest))
	if manifest.Counts[entry.Type] != 1 || manifest.RateLimit.GraphQLRemaining != nil {
		t.Fatalf("manifest = %+v", manifest)
	}
	if count, exists := manifest.Counts["pr_review_comment"]; !exists || count != 0 {
		t.Fatalf("selected type with no results missing from counts: %v", manifest.Counts)
	}
	if _, exists := manifest.Files["audit.jsonl"]; exists {
		t.Fatal("audit file listed when audit was not selected")
	}
	if _, err := os.Stat(filepath.Join(s.Dir(), "audit.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("audit file should be absent, stat error: %v", err)
	}
	payload, err := os.ReadFile(filepath.Join(s.Dir(), "SCHEMA.md"))
	must(t, err)
	if string(payload) != schema {
		t.Fatalf("schema = %q", payload)
	}
}
