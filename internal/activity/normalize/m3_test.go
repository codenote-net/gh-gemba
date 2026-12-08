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

func TestAuditAndDiscussionGolden(t *testing.T) {
	const rawAudit = `{"_document_id":"E1","@timestamp":1790812800123,"action":"issues.open","actor":"octocat","org":"acme","repo":"acme/api","hashed_token":"fictional","token_id":12,"nested":{"item":9007199254740993,"privateKey":"fictional","external_identity_nameid":"octocat@example.com","external_identity_username":"octocat","nested_array":[{"user_agent":"fixture","request_id":"fixture","actor_location":{"country_code":"XX"},"kept":true}]}}`
	at := time.Date(2026, 10, 1, 9, 0, 0, 0, time.FixedZone("offset", 9*60*60))
	discussion := Discussion{
		ID: "D1", Title: "Example", Body: "Proposal", Number: 4, CreatedAt: at, URL: "https://github.com/acme/api/discussions/4",
		Answer: &struct{ ID string }{ID: "C1"},
	}
	discussion.Author.Login = "octocat"
	discussion.Repository.NameWithOwner = "acme/api"
	discussion.Category.Name, discussion.Comments.TotalCount = "Ideas", 1
	comment := DiscussionComment{ID: "C1", Body: "Chosen", URL: discussion.URL + "#discussioncomment-1", CreatedAt: at.Add(time.Minute), IsAnswer: true}
	comment.Author.Login = "octocat"
	tests := map[string]func() (activity.Activity, error){
		"audit":              func() (activity.Activity, error) { return Audit(json.RawMessage(rawAudit), "rest.org.audit_log") },
		"discussion":         func() (activity.Activity, error) { return OpenedDiscussion(discussion) },
		"discussion_comment": func() (activity.Activity, error) { return CommentOnDiscussion(discussion, comment, true) },
	}
	for name, normalize := range tests {
		t.Run(name, func(t *testing.T) {
			event, err := normalize()
			if err != nil {
				t.Fatal(err)
			}
			got, err := json.Marshal(event)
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
