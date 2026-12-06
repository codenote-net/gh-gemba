package collect

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codenote-net/gh-gemba/internal/activity"
)

func TestCandidateOverlapSplittingAndInteractionBoundaries(t *testing.T) {
	from := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	var detailsCalls, inlineCalls atomic.Int32
	var split atomic.Bool
	client := localClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/acme/api/pulls/4/comments" {
			inlineCalls.Add(1)
			_, _ = fmt.Fprint(w, `[
				{"node_id":"line-start","user":{"login":"octocat"},"created_at":"2026-10-01T00:00:00Z","body":"Example","line":7,"pull_request_review_id":8},
				{"node_id":"line-end","user":{"login":"octocat"},"created_at":"2026-10-01T00:00:02Z"},
				{"node_id":"line-other","user":{"login":"other"},"created_at":"2026-10-01T00:00:01Z"}
			]`)
			return
		}
		var req struct {
			Query     string
			Variables struct {
				Query string
				IDs   []string
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		if strings.Contains(req.Query, "nodes(ids:") {
			detailsCalls.Add(1)
			if !slices.Equal(req.Variables.IDs, []string{"p1"}) || !strings.Contains(req.Query, "reviews(") || !strings.Contains(req.Query, "comments(") {
				t.Errorf("details request = %+v", req)
			}
			_, _ = fmt.Fprint(w, `{"data":{"nodes":[{"id":"p1","reviewThreads":{"nodes":[{"id":"thread"}]},
			  "reviews":{"nodes":[
			    {"id":"review-start","author":{"login":"octocat"},"state":"APPROVED","submittedAt":"2026-10-01T00:00:00Z"},
			    {"id":"review-end","author":{"login":"octocat"},"submittedAt":"2026-10-01T00:00:02Z"},
			    {"id":"review-other","author":{"login":"other"},"submittedAt":"2026-10-01T00:00:01Z"}
			  ]},"comments":{"nodes":[
			    {"id":"comment-start","author":{"login":"octocat"},"createdAt":"2026-10-01T00:00:00Z"},
			    {"id":"comment-end","author":{"login":"octocat"},"createdAt":"2026-10-01T00:00:02Z"},
			    {"id":"comment-before","author":{"login":"octocat"},"createdAt":"2026-09-30T23:59:59Z"}
			  ]}}]}}`)
			return
		}
		q := req.Variables.Query
		switch q {
		case "type:pr reviewed-by:octocat org:acme updated:>=2026-10-01T00:00:00Z":
			_, _ = fmt.Fprint(w, `{"data":{"search":{"issueCount":1001}}}`)
			return
		case "type:pr reviewed-by:octocat org:acme updated:2026-10-01T00:00:00Z..2026-10-01T00:00:01Z":
			split.Store(true)
		case "type:pr reviewed-by:octocat org:acme updated:>=2026-10-01T00:00:02Z",
			"commenter:octocat org:acme updated:>=2026-10-01T00:00:00Z",
			"type:pr reviewed-by:octocat repo:acme/api updated:>=2026-10-01T00:00:00Z",
			"commenter:octocat repo:acme/api updated:>=2026-10-01T00:00:00Z":
		default:
			t.Errorf("unexpected candidate query %q", q)
		}
		_, _ = fmt.Fprint(w, `{"data":{"search":{"issueCount":1,"nodes":[
			{"__typename":"PullRequest","id":"p1","number":4,"title":"Change API","prState":"MERGED","author":{"login":"author"},"repository":{"nameWithOwner":"acme/api"}}
		]}}}`)
	})
	collector := New(client, []string{"pr", "review", "comment"}, from.Add(3*time.Second))
	collector.RememberOpened([]activity.Activity{{
		ID: "pr_opened:p1", Type: "pr_opened", Repo: "acme/api",
		Subject: &activity.Subject{Kind: "pull_request", Number: 4, Title: "Change API", Author: "author", State: "MERGED"},
		Data:    json.RawMessage(`{"reviews_count":1,"comments_count":1}`),
	}})
	task := activity.SearchTask{Org: "acme", Type: "review", User: "octocat", From: from, To: from.Add(2 * time.Second)}
	reviews, err := collector.Run(t.Context(), task)
	if err != nil {
		t.Fatal(err)
	}
	if len(reviews) != 1 || reviews[0].ID != "pr_review:review-start" || reviews[0].Subject.State != "MERGED" {
		t.Fatalf("reviews = %+v", reviews)
	}
	task.Type = "comment"
	for _, org := range []string{"acme", ""} {
		task.Org, task.Repo = org, "acme/api"
		comments, err := collector.Run(t.Context(), task)
		if err != nil {
			t.Fatal(err)
		}
		if len(comments) != 2 || comments[0].ID != "issue_comment:comment-start" ||
			comments[1].ID != "pr_review_comment:line-start" || comments[1].Subject.Number != 4 {
			t.Fatalf("comments = %+v", comments)
		}
	}
	if !split.Load() || detailsCalls.Load() != 1 || inlineCalls.Load() != 1 {
		t.Fatalf("split = %v, details = %d, inline = %d", split.Load(), detailsCalls.Load(), inlineCalls.Load())
	}
}

func TestAuthoredPaginatesFilesAndReportsTruncation(t *testing.T) {
	client := localClient(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query     string
			Variables struct{ After string }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if strings.Contains(req.Query, "items: files(") {
			if req.Variables.After != "file-cursor" {
				t.Errorf("file cursor = %q", req.Variables.After)
			}
			_, _ = fmt.Fprint(w, `{"data":{"node":{"items":{"nodes":[{"path":"b.txt","changeType":"MODIFIED"}]}}}}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"data":{"search":{"issueCount":1,"nodes":[
			{"__typename":"PullRequest","id":"p","number":1,"createdAt":"2026-10-01T00:00:00Z","author":{"login":"octocat"},
			 "repository":{"nameWithOwner":"acme/api"},"changedFiles":3,"files":{"nodes":[{"path":"a.txt","changeType":"ADDED"}],
			 "pageInfo":{"hasNextPage":true,"endCursor":"file-cursor"}}}
		]}}}`)
	})
	from := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	events, err := New(client, nil, from).Run(t.Context(), activity.SearchTask{Type: "pr", Repo: "acme/api", User: "octocat", From: from, To: from.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || !strings.Contains(string(events[0].Data), `"path":"b.txt"`) ||
		!strings.Contains(string(events[0].Data), `"files_truncated":true`) {
		t.Fatalf("events = %+v", events)
	}
}
