package collect

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/codenote-net/gh-gemba/internal/activity"
	"github.com/codenote-net/gh-gemba/internal/ghclient"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func localClient(t *testing.T, handler http.HandlerFunc) *ghclient.Client {
	t.Helper()
	t.Setenv("GH_TOKEN", "fictional-token")
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	endpoint, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	cfg := ghclient.DefaultConfig()
	cfg.MaxRetries = 0
	cfg.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		req = req.Clone(req.Context())
		req.URL.Scheme, req.URL.Host = endpoint.Scheme, endpoint.Host
		return http.DefaultTransport.RoundTrip(req)
	})
	client, err := ghclient.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestSearchSplitsPaginatesAndFilters(t *testing.T) {
	const prefix = "type:issue author:octocat repo:acme/api created:"
	const whole = prefix + "2026-10-01T00:00:00Z..2026-10-01T00:00:03Z"
	const left = prefix + "2026-10-01T00:00:00Z..2026-10-01T00:00:01Z"
	const right = prefix + "2026-10-01T00:00:02Z..2026-10-01T00:00:03Z"
	seen := make(chan string, 10)
	client := localClient(t, func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Query     string
			Variables struct {
				Query string
				After string
				ID    string
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if request.Variables.ID != "" {
			seen <- "labels:" + request.Variables.ID + ":" + request.Variables.After
			_, _ = fmt.Fprint(w, `{"data":{"node":{"labels":{"nodes":[{"name":"second"}],"pageInfo":{"hasNextPage":false}}}}}`)
			return
		}
		if r.Method != http.MethodPost || !strings.Contains(request.Query, "... on Issue") || !strings.Contains(request.Query, "closedAt") {
			t.Error("missing issue projection")
		}
		seen <- request.Variables.Query + ":" + request.Variables.After
		switch request.Variables.Query {
		case whole:
			_, _ = fmt.Fprint(w, `{"data":{"search":{"issueCount":1001,"nodes":[]}}}`)
		case left:
			if request.Variables.After == "" {
				_, _ = fmt.Fprintf(w, `{"data":{"search":{"issueCount":2,"pageInfo":{"hasNextPage":true,"endCursor":"page-2"},"nodes":[%s]}}}`, issueNode("start", "2026-10-01T00:00:00Z", true))
			} else {
				_, _ = fmt.Fprintf(w, `{"data":{"search":{"issueCount":2,"pageInfo":{"hasNextPage":false},"nodes":[%s]}}}`, issueNode("next", "2026-10-01T00:00:01Z", false))
			}
		case right:
			_, _ = fmt.Fprintf(w, `{"data":{"search":{"issueCount":3,"pageInfo":{"hasNextPage":false},"nodes":[%s,%s,%s]}}}`,
				issueNode("last", "2026-10-01T00:00:03Z", false), issueNode("end", "2026-10-01T00:00:04Z", false),
				issueNode("before", "2026-09-30T23:59:59Z", false))
		default:
			t.Errorf("unexpected search query: %s", request.Variables.Query)
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	from := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	result, err := New(client, nil, time.Now()).Run(t.Context(), activity.SearchTask{
		Type: "issue", Repo: "acme/api", User: "octocat", From: from, To: from.Add(4 * time.Second),
	})
	if err != nil {
		t.Fatal(err)
	}
	close(seen)
	var requests, ids []string
	for request := range seen {
		requests = append(requests, request)
	}
	if !slices.Equal(requests, []string{whole + ":", left + ":", left + ":page-2", right + ":", "labels:start:label-page"}) {
		t.Fatalf("requests = %v", requests)
	}
	for _, item := range result {
		ids = append(ids, item.ID)
	}
	if !slices.Equal(ids, []string{"issue_opened:start", "issue_opened:next", "issue_opened:last"}) ||
		!strings.Contains(string(result[0].Data), `"labels":["first","second"]`) {
		t.Fatalf("activities = %+v", result)
	}
}

func TestSearchReportsUnsplittableWindow(t *testing.T) {
	client := localClient(t, func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Query     string
			Variables struct{ Query string }
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		if !strings.Contains(request.Query, "... on PullRequest") || !strings.Contains(request.Query, "changedFiles") ||
			request.Variables.Query != "type:pr author:octocat repo:acme/api created:2026-10-01T00:00:00Z..2026-10-01T00:00:00Z" {
			t.Errorf("unexpected request: %+v", request)
		}
		_, _ = fmt.Fprint(w, `{"data":{"search":{"issueCount":1001,"nodes":[]}}}`)
	})
	from := time.Date(2026, 10, 1, 0, 0, 0, 1, time.UTC)
	_, err := New(client, nil, time.Now()).Run(t.Context(), activity.SearchTask{
		Type: "pr", Repo: "acme/api", User: "octocat", From: from, To: from.Add(300 * time.Millisecond),
	})
	if err == nil || !strings.Contains(err.Error(), "1000 results in one second") {
		t.Fatalf("error = %v", err)
	}
}

func issueNode(id, at string, moreLabels bool) string {
	return fmt.Sprintf(`{"__typename":"Issue","id":%q,"number":1,"title":"Sample issue","state":"OPEN",
		"createdAt":%q,"author":{"login":"octocat"},"repository":{"nameWithOwner":"acme/api"},
		"labels":{"nodes":[{"name":"first"}],"pageInfo":{"hasNextPage":%t,"endCursor":"label-page"}}}`, id, at, moreLabels)
}
