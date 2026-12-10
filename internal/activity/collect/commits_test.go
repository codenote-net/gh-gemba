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
				_, _ = fmt.Fprint(w, `{"total_count":2,"items":[{"repository":{"full_name":"Acme/Two"}},{"repository":{"full_name":"other/skip"}}]}`)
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
				case "acme/one", "acme/three", "acme/two":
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
				Query        string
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
			_, _ = fmt.Fprint(w, `{"data":{"user":{"contributionsCollection":{"totalRepositoriesWithContributedCommits":2,"commitContributionsByRepository":[{"repository":{"nameWithOwner":"Acme/One"}},{"repository":{"nameWithOwner":"other/skip"}}]}}}}`)
		case strings.Contains(req.Query, "search("):
			want := "type:pr author:octocat org:acme "
			if strings.Contains(req.Variables.Query, " created:") {
				want += "created:" + from.Format(time.RFC3339) + ".." + lastSecond(to).Format(time.RFC3339)
			} else {
				want += "updated:>=" + from.Format(time.RFC3339)
			}
			if req.Variables.Query != want {
				t.Errorf("PR search = %q, want %q", req.Variables.Query, want)
			}
			// A later update moves the PR's timestamp past the collection period.
			_, _ = fmt.Fprintf(w, `{"data":{"search":{"issueCount":1,"nodes":[{"__typename":"PullRequest","id":"pr","number":2,
			 "createdAt":%q,"updatedAt":%q,"author":{"login":"octocat"},"repository":{"nameWithOwner":"Acme/API"}}]}}}`,
				from.Format(time.RFC3339), to.Add(time.Hour).Format(time.RFC3339))
		case strings.Contains(req.Query, "items: commits("):
			_, _ = fmt.Fprintf(w, `{"data":{"node":{"items":{"nodes":[
			 {"commit":{"oid":"same","message":"Example","authoredDate":"2025-09-30T23:00:00Z",
			 "committedDate":%q,"additions":5,"deletions":1,"author":{"user":{"login":"octocat"}}}},
			 {"commit":{"oid":"pr-only","message":"Example","authoredDate":%q,
			 "committedDate":%q,"author":{"user":{"login":"octocat"}}}},
			 {"commit":{"oid":"pr-outside","committedDate":%q,"author":{"user":{"login":"octocat"}}}}]}}}}`,
				from.Format(time.RFC3339), from.Format(time.RFC3339), from.Format(time.RFC3339), to.Format(time.RFC3339))
		case strings.Contains(req.Query, "object(oid:"):
			if strings.Contains(req.Query, `"same"`) {
				t.Error("already known stats were requested again")
			}
			_, _ = fmt.Fprint(w, `{"data":{"repository":{"c0":{"additions":9,"deletions":2}}}}`)
		default:
			t.Errorf("unexpected GraphQL query: %s", req.Query)
		}
	})
	collector := New(client, []string{"pr", "commit"}, to.Add(2*time.Hour))
	collector.RememberOpened([]activity.Activity{{Type: "pr_opened", Repo: "Acme/Three"}, {Type: "pr_opened", Repo: "other/skip"}})
	task := activity.SearchTask{Type: "pr", Org: "acme", User: "octocat", From: from, To: to}
	opened, err := collector.Run(t.Context(), task)
	if err != nil || len(opened) != 1 || opened[0].Type != "pr_opened" || opened[0].Repo != "Acme/API" {
		t.Fatalf("opened PRs = %+v, error = %v", opened, err)
	}
	task.Type = "commit"
	got, err := collector.Run(t.Context(), task)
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
	if len(got) != 5 || got[0].ID != "commit:acme/api@pr-only" || got[1].ID != "commit:acme/api@same" ||
		!slices.Equal(got[1].Sources, []string{"graphql.pull_request.commits", "rest.repository.commits"}) || !got[1].OccurredAt.Equal(from) ||
		!strings.Contains(string(got[1].Data), `"pr_number":2`) || !strings.Contains(string(got[2].Data), `"additions":9`) {
		t.Fatalf("normalized commits = %+v", got)
	}
	for _, commit := range got[:2] {
		if commit.Repo != opened[0].Repo || commit.Org != "Acme" {
			t.Errorf("commit %s repo = %q, org = %q; want repo %q and org Acme", commit.ID, commit.Repo, commit.Org, opened[0].Repo)
		}
	}
	for i, name := range []string{"Acme/One", "Acme/Three", "Acme/Two"} {
		commit := got[i+2]
		if commit.Repo != name || commit.Org != "Acme" || commit.ID != "commit:"+strings.ToLower(name)+"@solo" {
			t.Errorf("commit discovered outside the PR search = %+v, want repository %q", commit, name)
		}
	}
}

func TestDefaultBranchCommitRepositoryName(t *testing.T) {
	from := time.Date(2025, 10, 1, 0, 0, 0, 0, time.UTC)
	client := localClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/repos/acme/api/commits" {
			_, _ = fmt.Fprintf(w, `[{"sha":"solo","commit":{"committer":{"date":%q}}}]`, from.Format(time.RFC3339))
			return
		}
		var req struct{ Query string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		switch {
		case strings.Contains(req.Query, "search("):
			_, _ = fmt.Fprint(w, `{"data":{"search":{"issueCount":0,"nodes":[]}}}`)
		case strings.Contains(req.Query, "object(oid:"):
			repositoryFields, _, _ := strings.Cut(req.Query, "c0: object(")
			if !strings.Contains(repositoryFields, "nameWithOwner") {
				t.Error("commit metadata query is missing the repository name")
			}
			_, _ = fmt.Fprint(w, `{"data":{"repository":{"nameWithOwner":"Acme/API","c0":{"additions":1}}}}`)
		default:
			t.Errorf("unexpected GraphQL query: %s", req.Query)
		}
	})
	c := New(client, []string{"commit"}, from.Add(time.Hour))
	task := activity.SearchTask{Type: "commit", Repo: "acme/api", User: "octocat", From: from, To: from.Add(time.Hour)}
	for range 2 {
		got, err := c.Run(t.Context(), task)
		if err != nil || len(got) != 1 || got[0].Repo != "Acme/API" || got[0].Org != "Acme" || got[0].ID != "commit:acme/api@solo" {
			t.Fatalf("default branch commits = %+v, error = %v", got, err)
		}
	}
	if requests := client.Stats().Requests; requests != 3 {
		t.Fatalf("requests = %d, want one PR search, one commit listing, and one metadata query", requests)
	}
}
