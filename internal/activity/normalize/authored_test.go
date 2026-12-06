package normalize

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestAuthoredGolden(t *testing.T) {
	tests := map[string]string{
		"pr":    `{"__typename":"PullRequest","id":"pr-node","number":14,"title":"Add a retry","body":"First line\nSecond line","state":"MERGED","url":"https://github.com/acme/api/pull/14","createdAt":"2026-10-01T09:00:00+09:00","author":{"login":"octocat"},"repository":{"nameWithOwner":"acme/api"},"labels":{"nodes":[{"name":"second"},{"name":"first"},{"name":"first"}]},"mergedAt":"2026-10-02T09:00:00+09:00","additions":12,"deletions":2,"changedFiles":3,"closedAt":"2026-10-02T03:00:00Z","isDraft":true,"commits":{"totalCount":2},"reviews":{"totalCount":1},"comments":{"totalCount":5},"files":{"nodes":[{"path":"notes.txt","additions":2,"deletions":1,"changeType":"MODIFIED"}]},"baseRefName":"main","headRefName":"feature"}`,
		"issue": `{"__typename":"Issue","id":"issue-node","number":15,"title":"Report a timeout","body":"","state":"OPEN","comments":{"totalCount":4},"url":"https://github.com/acme/api/issues/15","createdAt":"2026-10-01T01:02:03Z","author":{"login":"octocat"},"repository":{"nameWithOwner":"acme/api"},"labels":{"nodes":[]}}`,
	}
	for kind, input := range tests {
		t.Run(kind, func(t *testing.T) {
			var node SearchNode
			if err := json.Unmarshal([]byte(input), &node); err != nil {
				t.Fatal(err)
			}
			item, err := Authored(node)
			if err != nil {
				t.Fatal(err)
			}
			got, err := json.Marshal(item)
			if err != nil {
				t.Fatal(err)
			}
			want, err := os.ReadFile(filepath.Join("testdata", kind+".golden"))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, bytes.TrimSpace(want)) {
				t.Fatalf("got %s\nwant %s", got, want)
			}
		})
	}
}
