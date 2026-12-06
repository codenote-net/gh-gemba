package collect

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codenote-net/gh-gemba/internal/activity"
)

func TestCommitDiscoveryAndDeduplication(t *testing.T) {
	from := time.Date(2025, 10, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(400 * 24 * time.Hour)
	var mu sync.Mutex
	var windows [][2]time.Time
	var listed []string
	client := localClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			switch r.URL.Path {
			case "/search/commits":
				if q := r.URL.Query().Get("q"); !strings.HasPrefix(q, "author:octocat org:acme committer-date:") {
					t.Errorf("search = %q", q)
				}
				_, _ = fmt.Fprint(w, `{"total_count":2,"items":[{"repository":{"full_name":"acme/two"}},{"repository":{"full_name":"other/skip"}}]}`)
			default:
				repo := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/repos/"), "/commits")
				mu.Lock()
				listed = append(listed, repo)
				mu.Unlock()
				if r.URL.Query().Get("author") != "octocat" || r.URL.Query().Get("since") != from.Format(time.RFC3339) ||
					r.URL.Query().Get("until") != lastSecond(to).Format(time.RFC3339) {
					t.Errorf("commit filters = %q", r.URL.RawQuery)
				}
				switch repo {
				case "acme/api":
					_, _ = fmt.Fprintf(w, `[{"sha":"same","commit":{"message":"Example","author":{"date":"2025-09-30T23:00:00Z"},"committer":{"date":%q}}},
					 {"sha":"outside","commit":{"committer":{"date":%q}}}]`, from.Format(time.RFC3339), to.Format(time.RFC3339))
				case "acme/one":
					_, _ = fmt.Fprintf(w, `[{"sha":"solo","commit":{"message":"Example","author":{"date":"2025-09-30T23:00:00Z"},"committer":{"date":%q}}}]`, from.Format(time.RFC3339))
				default:
					_, _ = fmt.Fprint(w, "[]")
				}
			}
			return
		}
		var req struct {
			Query     string
			Variables struct {
				From, To     time.Time
				Organization string
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		switch {
		case strings.Contains(req.Query, "organization(login:"):
			_, _ = fmt.Fprint(w, `{"data":{"organization":{"id":"organization"}}}`)
		case strings.Contains(req.Query, "contributionsCollection"):
			if req.Variables.Organization != "organization" || req.Variables.To.Sub(req.Variables.From) > 365*24*time.Hour {
				t.Errorf("invalid contribution window: %+v", req.Variables)
			}
			mu.Lock()
			windows = append(windows, [2]time.Time{req.Variables.From, req.Variables.To})
			mu.Unlock()
			_, _ = fmt.Fprint(w, `{"data":{"user":{"contributionsCollection":{"totalRepositoriesWithContributedCommits":2,"commitContributionsByRepository":[{"repository":{"nameWithOwner":"acme/one"}},{"repository":{"nameWithOwner":"other/skip"}}]}}}}`)
		case strings.Contains(req.Query, "search("):
			_, _ = fmt.Fprint(w, `{"data":{"search":{"issueCount":1,"nodes":[{"__typename":"PullRequest","id":"pr","number":2,
			 "updatedAt":"2025-10-01T00:00:00Z","author":{"login":"octocat"},"repository":{"nameWithOwner":"acme/api"}}]}}}`)
		case strings.Contains(req.Query, "items: commits("):
			_, _ = fmt.Fprint(w, `{"data":{"node":{"items":{"nodes":[{"commit":{"oid":"same","message":"Example","authoredDate":"2025-09-30T23:00:00Z",
			 "committedDate":"2025-10-01T00:00:00Z","additions":5,"deletions":1,"author":{"user":{"login":"octocat"}}}}]}}}}`)
		case strings.Contains(req.Query, "object(oid:"):
			if strings.Contains(req.Query, `"same"`) {
				t.Error("already known stats were requested again")
			}
			_, _ = fmt.Fprint(w, `{"data":{"repository":{"c0":{"additions":9,"deletions":2}}}}`)
		default:
			t.Errorf("unexpected GraphQL query: %s", req.Query)
		}
	})
	collector := New(client, []string{"commit"}, to)
	collector.RememberOpened([]activity.Activity{{Type: "pr_opened", Repo: "acme/three"}, {Type: "pr_opened", Repo: "other/skip"}})
	got, err := collector.Run(t.Context(), activity.SearchTask{Type: "commit", Org: "acme", User: "octocat", From: from, To: to})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(windows) != 2 || !windows[0][0].Equal(from) || !windows[0][1].Equal(windows[1][0]) || !windows[1][1].Equal(to) {
		t.Fatalf("contribution windows = %+v", windows)
	}
	if !slices.Equal(listed, []string{"acme/api", "acme/one", "acme/three", "acme/two"}) {
		t.Fatalf("listed = %v", listed)
	}
	if len(got) != 2 || got[0].ID != "commit:acme/api@same" || got[1].ID != "commit:acme/one@solo" ||
		len(got[0].Sources) != 2 || !got[0].OccurredAt.Equal(from) ||
		!strings.Contains(string(got[0].Data), `"pr_number":2`) || !strings.Contains(string(got[1].Data), `"additions":9`) {
		t.Fatalf("normalized commits = %+v", got)
	}
}
