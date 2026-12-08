package collect

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/codenote-net/gh-gemba/internal/activity"
)

func TestDiscussionCollection(t *testing.T) {
	requests := make(chan string, 20)
	client := localClient(t, func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Query     string
			Variables struct{ Query, ID, After string }
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		vars := request.Variables
		requests <- vars.Query + vars.ID + vars.After
		const discussion = `{"id":"D1","number":4,"title":"Example","body":"First","url":"https://github.com/acme/api/discussions/4","createdAt":"2026-10-01T00:00:00Z","closed":true,"author":{"login":"octocat"},"repository":{"nameWithOwner":"acme/api"},"category":{"name":"Ideas"},"answer":{"id":"R1"},"comments":{"totalCount":2}}`
		switch {
		case vars.ID == "D1":
			if !strings.Contains(request.Query, "replies(first:25)") {
				t.Error("missing initial reply page")
			}
			_, _ = fmt.Fprint(w, `{"data":{"node":{"items":{"nodes":[{"id":"C0","createdAt":"2026-09-30T23:59:59Z","author":{"login":"other-cat"},"replies":{"nodes":[{"id":"R1","createdAt":"2026-10-01T00:00:00Z","body":"Answer","isAnswer":true,"author":{"login":"Octocat"}}],"pageInfo":{"hasNextPage":true,"endCursor":"reply-next"}}},{"id":"C1","createdAt":"2026-10-01T00:00:01Z","body":"Comment","author":{"login":"octocat"}},{"id":"C2","createdAt":"2026-10-01T00:00:01Z","author":{"login":"other-cat"}}],"pageInfo":{"hasNextPage":false}}}}}`)
		case vars.ID == "C0":
			if vars.After != "reply-next" {
				t.Error("missing reply cursor")
			}
			_, _ = fmt.Fprint(w, `{"data":{"node":{"items":{"nodes":[{"id":"R2","createdAt":"2026-10-02T00:00:00Z","author":{"login":"octocat"}},{"id":"R3","createdAt":"2026-10-01T00:00:02Z","author":{"login":"octocat"}}],"pageInfo":{"hasNextPage":false}}}}}`)
		case strings.Contains(vars.Query, "repo:acme/disabled "):
			_, _ = fmt.Fprint(w, `{"data":{"search":{"issueCount":0,"nodes":[]}}}`)
		case strings.HasPrefix(vars.Query, "author:octocat "):
			if !strings.Contains(request.Query, "type:DISCUSSION") ||
				!strings.HasSuffix(vars.Query, "created:2026-10-01T00:00:00Z..2026-10-01T23:59:59Z") {
				t.Error("invalid discussion author search")
			}
			_, _ = fmt.Fprintf(w, `{"data":{"search":{"issueCount":1,"nodes":[%s]}}}`, discussion)
		case strings.HasPrefix(vars.Query, "commenter:octocat "):
			if !strings.HasSuffix(vars.Query, "updated:>=2026-10-01T00:00:00Z") {
				t.Error("discussion candidate search must remain open-ended")
			}
			_, _ = fmt.Fprintf(w, `{"data":{"search":{"issueCount":2,"nodes":[%s,%s]}}}`, discussion, discussion)
		default:
			t.Errorf("unexpected request %+v", vars)
		}
	})
	from := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	task := activity.SearchTask{Type: "discussion", Repo: "acme/api", User: "octocat", From: from, To: from.Add(24 * time.Hour)}
	collector := New(client, nil, task.To)
	events, err := collector.Run(t.Context(), task)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, event := range events {
		ids = append(ids, event.ID)
		if event.Subject.Kind != "discussion" || event.Subject.Number != 4 || event.Subject.State != "CLOSED" {
			t.Fatalf("incorrect discussion subject: %+v", event.Subject)
		}
	}
	if !slices.Equal(ids, []string{"discussion_opened:D1", "discussion_comment:R1", "discussion_comment:R3", "discussion_comment:C1"}) ||
		string(events[1].Data) != `{"body":"Answer","is_reply":true,"is_answer":true}` {
		t.Fatalf("events = %v", ids)
	}

	task.Org, task.Repo = "acme", ""
	overlap, err := collector.Run(t.Context(), task)
	if err != nil || len(overlap) != len(events) || len(requests) != 6 {
		t.Fatalf("overlap events=%d requests=%d error=%v", len(overlap), len(requests), err)
	}
	task.Org, task.Repo = "", "acme/disabled"
	disabled, err := collector.Run(t.Context(), task)
	if err != nil || len(disabled) != 0 {
		t.Fatalf("disabled discussions returned %d events and error %v", len(disabled), err)
	}
}
