package normalize

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/codenote-net/gh-gemba/internal/activity"
)

func TestNewTypesGolden(t *testing.T) {
	at := time.Date(2026, 10, 1, 9, 0, 0, 0, time.FixedZone("offset", 9*60*60))
	parent := SearchNode{Typename: "PullRequest", Number: 2, Title: "Adjust API", State: "OPEN"}
	parent.Repository.NameWithOwner = "acme/api"
	parent.Author.Login = "author"
	event := Interaction{ID: "node", Body: "Example", URL: "https://github.com/acme/api/pull/2", State: "APPROVED",
		CreatedAt: at, SubmittedAt: at}
	event.Author.Login = "octocat"
	line, review := 9, 12
	inline := ReviewComment{ID: "inline", Body: "Example", URL: "https://github.com/acme/api/pull/2",
		CreatedAt: at, Line: &line, ReviewID: &review, Path: "example.txt"}
	inline.User.Login = "octocat"
	tests := map[string]func() (activity.Activity, error){
		"review":  func() (activity.Activity, error) { return Review(parent, event) },
		"comment": func() (activity.Activity, error) { return Comment(parent, event) },
		"inline":  func() (activity.Activity, error) { return InlineComment(parent, inline) },
		"commit": func() (activity.Activity, error) {
			return Commit("Acme/API", "octocat", "https://github.com/acme/api/commit/abc", CommitData{
				SHA: "abc", Message: "Example", AuthoredAt: at.Add(-time.Hour), CommittedAt: at,
				Additions: 4, Deletions: 1, PRNumber: 2,
			}, []string{"graphql.pull_request.commits"})
		},
	}
	for name, normalize := range tests {
		t.Run(name, func(t *testing.T) {
			item, err := normalize()
			if err != nil {
				t.Fatal(err)
			}
			got, err := json.Marshal(item)
			if err != nil {
				t.Fatal(err)
			}
			want, err := os.ReadFile(filepath.Join("testdata", name+".golden"))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, bytes.TrimSpace(want)) {
				t.Fatalf("got %s\nwant %s", got, want)
			}
		})
	}
}
