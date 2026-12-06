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
	must(t, s.WriteOutputs(activity.Manifest{SchemaVersion: 1, Status: "complete"}, schema))
	raw, err := os.ReadFile(filepath.Join(s.Dir(), "manifest.json"))
	must(t, err)
	var manifest activity.Manifest
	must(t, json.Unmarshal(raw, &manifest))
	if manifest.Counts[entry.Type] != 1 || manifest.RateLimit.GraphQLRemaining != nil {
		t.Fatalf("manifest = %+v", manifest)
	}
	payload, err := os.ReadFile(filepath.Join(s.Dir(), "SCHEMA.md"))
	must(t, err)
	if string(payload) != schema {
		t.Fatalf("schema = %q", payload)
	}
}
