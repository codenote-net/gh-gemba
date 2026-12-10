package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/codenote-net/gh-gemba/internal/activity"
	"github.com/codenote-net/gh-gemba/internal/ghclient"
)

type collectionTransport func(*http.Request) (*http.Response, error)

func (f collectionTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func testAPIFactory(t *testing.T, handle func(http.ResponseWriter, *http.Request, string)) apiFactory {
	t.Helper()
	t.Setenv("GH_TOKEN", "fictional-token")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Variables struct{ Query string }
		}
		if r.Method == http.MethodPost {
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
		}
		handle(w, r, request.Variables.Query)
	}))
	t.Cleanup(server.Close)
	endpoint, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return func(stderr io.Writer) (*ghclient.Client, error) {
		config := ghclient.DefaultConfig()
		config.WaitLog = stderr
		config.MaxRetries = 0
		config.AuditInterval = 0
		config.Transport = collectionTransport(func(req *http.Request) (*http.Response, error) {
			req = req.Clone(req.Context())
			req.URL.Scheme, req.URL.Host = endpoint.Scheme, endpoint.Host
			return http.DefaultTransport.RoundTrip(req)
		})
		return ghclient.New(config)
	}
}

func fixtureItem(w http.ResponseWriter, query string) {
	typename, id := "Issue", "issue-1"
	if strings.HasPrefix(query, "type:pr ") {
		typename, id = "PullRequest", "pr-1"
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprintf(w, `{"data":{"search":{"issueCount":1,"pageInfo":{"hasNextPage":false},"nodes":[
		{"__typename":%q,"id":%q,"number":1,"createdAt":"2026-10-01T00:00:00Z",
		"title":"Example","state":"OPEN","author":{"login":"octocat"},"repository":{"nameWithOwner":"acme/api"}}
	]},"rateLimit":{"cost":1,"remaining":100,"resetAt":"2026-10-02T00:00:00Z"}}}`, typename, id)
}

type runOutput struct {
	dir        string
	stderr     string
	err        error
	activities []byte
	manifest   activity.Manifest
}

func runCollection(t *testing.T, ctx context.Context, out string, factory apiFactory, extra ...string) runOutput {
	t.Helper()
	return runCollectionVersion(t, ctx, out, "test", factory, extra...)
}

func runCollectionVersion(t *testing.T, ctx context.Context, out, version string, factory apiFactory, extra ...string) runOutput {
	t.Helper()
	var stdout, stderr bytes.Buffer
	command := newActivityCollectCommand(version, factory)
	command.SilenceUsage, command.SilenceErrors = true, true
	command.SetOut(&stdout)
	command.SetErr(&stderr)
	if !slices.ContainsFunc(extra, func(arg string) bool { return strings.HasPrefix(arg, "--types") }) {
		extra = append(extra, "--types=pr,issue")
	}
	command.SetArgs(append([]string{
		"--user", "octocat", "--repo", "acme/api", "--from", "2026-10-01", "--to", "2026-10-02", "--out", out,
	}, extra...))
	runErr := command.ExecuteContext(ctx)
	result := runOutput{dir: strings.TrimSpace(stdout.String()), stderr: stderr.String(), err: runErr}
	if result.dir == "" || strings.Count(stdout.String(), "\n") != 1 {
		t.Fatalf("expected only the output path on stdout, got %q, error %v", stdout.String(), runErr)
	}
	read := func(name string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(result.dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	result.activities = read("activities.jsonl")
	if err := json.Unmarshal(read("manifest.json"), &result.manifest); err != nil {
		t.Fatal(err)
	}
	if string(read("SCHEMA.md")) != activitySchema {
		t.Fatal("schema differs from the embedded copy")
	}
	return result
}

func TestActivityCollectResumeAndForce(t *testing.T) {
	var issueCalls, prCalls atomic.Int32
	factory := testAPIFactory(t, func(w http.ResponseWriter, _ *http.Request, query string) {
		switch {
		case strings.HasPrefix(query, "type:issue "):
			issueCalls.Add(1)
		case strings.HasPrefix(query, "type:pr "):
			if prCalls.Add(1) == 1 {
				w.WriteHeader(http.StatusUnprocessableEntity)
				return
			}
		default:
			t.Errorf("unexpected query %q", query)
		}
		fixtureItem(w, query)
	})
	out := t.TempDir()
	partial := runCollectionVersion(t, t.Context(), out, "v0.1.0", factory)
	if ExitCode(partial.err) != 2 || partial.manifest.Status != "failed" || partial.manifest.ToolVersion != "v0.1.0" ||
		partial.manifest.Tasks[0].Status != activity.Done || partial.manifest.Tasks[1].Status != activity.Failed ||
		!strings.Contains(partial.manifest.Tasks[1].Reason, "422") || partial.manifest.Counts["issue_opened"] != 1 ||
		partial.manifest.Counts["pr_opened"] != 0 {
		t.Fatalf("partial run: err = %v, manifest = %+v", partial.err, partial.manifest)
	}

	resumed := runCollectionVersion(t, t.Context(), out, "v0.2.0", factory)
	if resumed.err != nil || issueCalls.Load() != 1 || prCalls.Load() != 2 || resumed.manifest.ToolVersion != "v0.2.0" ||
		!strings.Contains(resumed.stderr, "Already done") || resumed.manifest.Status != "complete" ||
		resumed.manifest.Counts["issue_opened"] != 1 || resumed.manifest.Counts["pr_opened"] != 1 ||
		resumed.manifest.Tasks[1].Requests != 2 ||
		resumed.manifest.RateLimit.GraphQLRemaining == nil || *resumed.manifest.RateLimit.GraphQLRemaining != 100 {
		t.Fatalf("resumed run: err = %v, manifest = %+v, calls = %d/%d", resumed.err, resumed.manifest, issueCalls.Load(), prCalls.Load())
	}
	twice := runCollectionVersion(t, t.Context(), out, "v0.3.0", func(io.Writer) (*ghclient.Client, error) {
		t.Fatal("completed run opened an API client")
		return nil, nil
	})
	if twice.manifest.ToolVersion != resumed.manifest.ToolVersion ||
		!twice.manifest.StartedAt.Equal(resumed.manifest.StartedAt) || !twice.manifest.FinishedAt.Equal(resumed.manifest.FinishedAt) {
		t.Errorf("checkpoint-only run changed acquisition metadata: version = %q, times = [%s, %s]; want %q, [%s, %s]",
			twice.manifest.ToolVersion, twice.manifest.StartedAt, twice.manifest.FinishedAt,
			resumed.manifest.ToolVersion, resumed.manifest.StartedAt, resumed.manifest.FinishedAt)
	}
	forced := runCollectionVersion(t, t.Context(), out, "v0.3.0", factory, "--force")
	if twice.err != nil || forced.err != nil || issueCalls.Load() != 2 || prCalls.Load() != 3 ||
		forced.manifest.ToolVersion != "v0.3.0" ||
		twice.dir != forced.dir || !bytes.Equal(resumed.activities, twice.activities) || !bytes.Equal(twice.activities, forced.activities) {
		t.Fatalf("resume/force mismatch: rerun = %v, force = %v, calls = %d/%d", twice.err, forced.err, issueCalls.Load(), prCalls.Load())
	}
}

func TestActivityCollectCheckpointWithoutToolVersion(t *testing.T) {
	factory := testAPIFactory(t, func(w http.ResponseWriter, _ *http.Request, query string) {
		fixtureItem(w, query)
	})
	out := t.TempDir()
	first := runCollectionVersion(t, t.Context(), out, "", factory)
	if first.err != nil || first.manifest.ToolVersion != "" {
		t.Fatalf("initial run error = %v, tool version = %q", first.err, first.manifest.ToolVersion)
	}
	rerun := runCollectionVersion(t, t.Context(), out, "v0.2.0", func(io.Writer) (*ghclient.Client, error) {
		t.Fatal("completed run opened an API client")
		return nil, nil
	})
	if rerun.err != nil || rerun.manifest.ToolVersion != "v0.2.0" {
		t.Fatalf("rerun error = %v, tool version = %q", rerun.err, rerun.manifest.ToolVersion)
	}
}

func TestActivityCollectCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var issueCalls, prCalls atomic.Int32
	factory := testAPIFactory(t, func(w http.ResponseWriter, r *http.Request, query string) {
		if strings.HasPrefix(query, "type:issue ") {
			issueCalls.Add(1)
		} else if prCalls.Add(1) == 1 {
			cancel()
			<-r.Context().Done()
			return
		}
		fixtureItem(w, query)
	})
	out := t.TempDir()
	interrupted := runCollection(t, ctx, out, factory, "--strict")
	if ExitCode(interrupted.err) != 2 || !errors.Is(interrupted.err, context.Canceled) ||
		interrupted.manifest.Status != "interrupted" || interrupted.manifest.Counts["issue_opened"] != 1 {
		t.Fatalf("interrupted run: error = %v, manifest = %+v", interrupted.err, interrupted.manifest)
	}
	resumed := runCollection(t, t.Context(), out, factory)
	if resumed.err != nil || resumed.manifest.Status != "complete" ||
		issueCalls.Load() != 1 || prCalls.Load() != 2 {
		t.Fatalf("resumed run: error = %v, manifest = %+v, calls = %d/%d", resumed.err, resumed.manifest, issueCalls.Load(), prCalls.Load())
	}
}

func TestActivityCollectSkipDoesNotFailRun(t *testing.T) {
	factory := testAPIFactory(t, func(w http.ResponseWriter, _ *http.Request, _ string) {
		w.WriteHeader(http.StatusForbidden)
	})
	result := runCollection(t, t.Context(), t.TempDir(), factory, "--types=issue")
	if result.err != nil || len(result.activities) != 0 || result.manifest.Status != "complete" ||
		len(result.manifest.Skipped) != 1 || result.manifest.Tasks[0].Status != activity.Skipped ||
		!strings.Contains(result.stderr, "skipped") {
		t.Fatalf("skipped run: error = %v, manifest = %+v", result.err, result.manifest)
	}
}

func TestActivityCollectStrict(t *testing.T) {
	for _, tt := range []struct {
		name            string
		response        int
		partialSSO      bool
		normal, strict  int
		status, warning string
		skips           int
	}{
		{name: "complete", response: http.StatusOK, status: "complete"},
		{name: "skipped", response: http.StatusForbidden, strict: 3, status: "complete", warning: "skipped", skips: 1},
		{name: "partial SSO", response: http.StatusOK, partialSSO: true, strict: 3, status: "complete", warning: "partial results due to missing GitHub SSO"},
		{name: "failed", response: http.StatusUnprocessableEntity, normal: 2, strict: 3, status: "failed", warning: "failed"},
		{name: "unauthorized", response: http.StatusUnauthorized, normal: 1, strict: 1, status: "failed", warning: "authentication failed"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			factory := testAPIFactory(t, func(w http.ResponseWriter, _ *http.Request, query string) {
				if strings.HasPrefix(query, "type:pr ") {
					if tt.response != http.StatusOK {
						w.WriteHeader(tt.response)
						return
					}
					if tt.partialSSO {
						w.Header().Set("X-GitHub-SSO", "partial-results; organizations=123")
					}
				}
				fixtureItem(w, query)
			})
			out := t.TempDir()
			normal := runCollection(t, t.Context(), out, factory)
			if ExitCode(normal.err) != tt.normal {
				t.Fatalf("normal run error = %v, want exit %d", normal.err, tt.normal)
			}
			before, err := os.ReadFile(filepath.Join(normal.dir, "index.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			if tt.response == http.StatusOK {
				factory = func(io.Writer) (*ghclient.Client, error) {
					t.Fatal("completed run opened an API client")
					return nil, nil
				}
			}
			strict := runCollection(t, t.Context(), out, factory, "--strict")
			if ExitCode(strict.err) != tt.strict || strict.manifest.Status != tt.status ||
				len(strict.manifest.Skipped) != tt.skips || !strings.Contains(strict.stderr, tt.warning) {
				t.Fatalf("strict run error = %v, want exit %d, manifest = %+v, stderr = %q", strict.err, tt.strict, strict.manifest, strict.stderr)
			}
			if normal.dir != strict.dir || !bytes.Equal(normal.activities, strict.activities) {
				t.Fatal("strict mode changed the output directory or activities")
			}
			after, err := os.ReadFile(filepath.Join(strict.dir, "index.jsonl"))
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("strict mode changed the index, read error = %v", err)
			}
		})
	}
}

func TestCombinedScopesAndTypeSelection(t *testing.T) {
	var hits atomic.Int32
	factory := testAPIFactory(t, func(w http.ResponseWriter, _ *http.Request, query string) {
		if !strings.HasPrefix(query, "type:pr author:octocat ") {
			t.Errorf("unexpected type query %q", query)
		}
		hits.Add(1)
		fixtureItem(w, query)
	})
	out := t.TempDir()
	run := runCollection(t, t.Context(), out, factory, "--org=acme", "--types=pr")
	if run.err != nil || len(run.manifest.Tasks) != 2 || run.manifest.Counts["pr_opened"] != 1 ||
		run.manifest.Counts["issue_opened"] != 0 || hits.Load() != 2 {
		t.Fatalf("combined run = %+v, requests = %d", run, hits.Load())
	}
	resume := runCollection(t, t.Context(), out, factory, "--org=acme", "--types=pr")
	if resume.err != nil || hits.Load() != 2 || !bytes.Equal(run.activities, resume.activities) {
		t.Fatalf("combined resume = %+v, requests = %d", resume, hits.Load())
	}
}

func TestDryRunDoesNotOpenClientOrWriteFiles(t *testing.T) {
	out := filepath.Join(t.TempDir(), "absent")
	var stdout bytes.Buffer
	command := newActivityCollectCommand("test", func(io.Writer) (*ghclient.Client, error) {
		t.Fatal("dry run opened the API client")
		return nil, nil
	})
	command.SetOut(&stdout)
	command.SetArgs([]string{"--user", "octocat", "--org", "acme", "--repo", "acme/api", "--from", "2026-10-01", "--to", "2026-10-02",
		"--out", out, "--dry-run", "--force", "--strict"})
	if err := command.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry run created output: %v", err)
	}
	if got := stdout.String(); !strings.Contains(got, "review org:acme") ||
		!strings.Contains(got, "commit repo:acme/api") || !strings.Contains(got, "Actual counts depend") {
		t.Fatalf("dry run stdout = %q", got)
	}
}
