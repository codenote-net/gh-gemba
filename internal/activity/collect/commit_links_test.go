package collect

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codenote-net/gh-gemba/internal/activity"
)

func TestDefaultCommitLinksShareStatisticsBatches(t *testing.T) {
	const fromText = "2026-10-01T00:00:00Z"
	from, err := time.Parse(time.RFC3339, fromText)
	if err != nil {
		t.Fatal(err)
	}
	sha := []string{"squash", "merge", "rebase-tip", "rebase-earlier", "unrelated", "ambiguous", "wrong-base", "truncated", "denied"}
	for i := range 43 {
		sha = append(sha, fmt.Sprintf("extra-%02d", i))
	}
	aliases := regexp.MustCompile(`(c[0-9]+): object\(oid:"([^"]+)"\)`)
	var requests, graphRequests atomic.Int32
	client := localClient(t, func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			commits := make([]map[string]any, 0, len(sha))
			for _, id := range sha {
				commits = append(commits, map[string]any{"sha": id, "commit": map[string]any{
					"message":   "No textual hint",
					"committer": map[string]string{"date": fromText},
				}})
			}
			if err := json.NewEncoder(w).Encode(commits); err != nil {
				t.Error(err)
			}
			return
		}
		graphRequests.Add(1)
		var request struct{ Query string }
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		batch := aliases.FindAllStringSubmatch(request.Query, -1)
		if len(batch) == 0 || len(batch) > 50 || !strings.Contains(request.Query, "associatedPullRequests") {
			t.Errorf("invalid statistics batch of %d", len(batch))
		}
		repo := map[string]any{"defaultBranchRef": map[string]string{"name": "main"}}
		payload := map[string]any{"data": map[string]any{"repository": repo}}
		pr := func(number int, branch, oid string) map[string]any {
			return map[string]any{"number": number, "merged": true, "baseRefName": branch,
				"repository": map[string]string{"nameWithOwner": "Acme/API"}, "mergeCommit": map[string]string{"oid": oid}}
		}
		for _, alias := range batch {
			var associated []map[string]any
			switch alias[2] {
			case "squash":
				associated = append(associated, pr(1, "main", "squash"))
			case "merge":
				associated = append(associated, pr(2, "main", "merge"), pr(97, "main", "a-different-tip"))
			case "rebase-tip", "rebase-earlier":
				associated = append(associated, pr(3, "main", "rebase-tip"))
			case "ambiguous":
				associated = append(associated, pr(90, "main", "other-a"), pr(91, "main", "other-b"))
			case "wrong-base":
				associated = append(associated, pr(92, "release", "wrong-base"))
			case "truncated", "denied":
				associated = append(associated, pr(93, "main", alias[2]))
			}
			repo[alias[1]] = map[string]any{"additions": 3, "deletions": 1, "associatedPullRequests": map[string]any{
				"nodes": associated, "pageInfo": map[string]bool{"hasNextPage": alias[2] == "truncated"},
			}}
			if alias[2] == "denied" {
				payload["errors"] = []map[string]any{{"path": []string{"repository", alias[1], "associatedPullRequests"}}}
			}
		}
		if err := json.NewEncoder(w).Encode(payload); err != nil {
			t.Error(err)
		}
	})
	c := New(client, []string{"commit"}, from)
	records, err := c.loadDefaultCommits(t.Context(), activity.SearchTask{User: "octocat", From: from, To: from.Add(time.Hour)}, "acme/api", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"squash": 1, "merge": 2, "rebase-tip": 3, "rebase-earlier": 3}
	for _, record := range records {
		if got := record.data; got.PRNumber != 0 || got.MergePRNumber != want[got.SHA] || got.Additions != 3 {
			t.Errorf("unexpected commit metadata: %+v", got)
		}
	}
	if len(records) != len(sha) || requests.Load() != 3 || graphRequests.Load() != 2 {
		t.Fatalf("records=%d, HTTP=%d, GraphQL=%d", len(records), requests.Load(), graphRequests.Load())
	}
}
