package cmd

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codenote-net/gh-gemba/internal/ghclient"
)

func TestEnterpriseExpansionAndAuditResume(t *testing.T) {
	var graph, audit, memberIssues, repoIssues atomic.Int32
	from := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	const phrase = "actor:octocat created:2026-10-01T00:00:00Z..2026-10-02T00:00:00Z"
	factory := testAPIFactory(t, func(w http.ResponseWriter, r *http.Request, query string) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			if query != "" {
				if strings.Contains(query, "org:acme-labs ") {
					_, _ = fmt.Fprint(w, `{"data":{"search":{"issueCount":0,"nodes":[]}}}`)
					return
				}
				switch query {
				case "type:issue author:octocat org:acme created:2026-10-01T00:00:00Z..2026-10-01T23:59:59Z":
					memberIssues.Add(1)
				case "type:issue author:octocat repo:acme/api created:2026-10-01T00:00:00Z..2026-10-01T23:59:59Z":
					repoIssues.Add(1)
				default:
					t.Errorf("unplanned scope: %q", query)
				}
				fixtureItem(w, query)
				return
			}
			if graph.Add(1)%2 == 1 {
				w.Header().Set("X-GitHub-SSO", "partial-results; organizations=123")
				_, _ = fmt.Fprint(w, `{"data":{"enterprise":{"organizations":{"nodes":[{"login":"Acme"}],"pageInfo":{"hasNextPage":true,"endCursor":"second"}}}}}`)
			} else {
				_, _ = fmt.Fprint(w, `{"data":{"enterprise":{"organizations":{"nodes":[{"login":"acme"}],"pageInfo":{"hasNextPage":false}}}}}`)
			}
			return
		}

		if r.URL.Path == "/orgs/acme-labs/audit-log" {
			_, _ = fmt.Fprint(w, "[]")
			return
		}
		if r.URL.Path != "/enterprises/acme-inc/audit-log" {
			t.Errorf("unexpected audit endpoint %s", r.URL.Path)
		}
		params := r.URL.Query()
		if params.Get("phrase") != phrase || params.Get("per_page") != "100" || params.Get("include") != "web" {
			t.Errorf("audit parameters = %v", params)
		}
		audit.Add(1)
		switch params.Get("after") {
		case "":
			w.Header().Set("Link", fmt.Sprintf("<https://api.github.com%s?%s&after=next>; rel=\"next\"", r.URL.Path, r.URL.RawQuery))
			_, _ = fmt.Fprintf(w, `[{"_document_id":"end","@timestamp":%d,"actor":"octocat","action":"issues.open"},`+
				`{"_document_id":"other","@timestamp":%d,"actor":"other-cat","action":"issues.open"}]`,
				from.Add(24*time.Hour).UnixMilli(), from.UnixMilli())
		case "next":
			w.Header().Set("X-GitHub-SSO", "partial-results; organizations=123")
			_, _ = fmt.Fprintf(w, `[{"_document_id":"start","@timestamp":%d,"created_at":0,"actor":"octocat",`+
				`"action":"issues.open","org":"acme","repo":"acme/api","hashed_token":"fixture","token_id":1,`+
				`"request_access_security_header":"fixture","nested":[{"Authorization":"fixture","number":7}]},`+
				`{"_document_id":"before","@timestamp":%d,"actor":"octocat","action":"issues.open"}]`,
				from.UnixMilli(), from.Add(-time.Millisecond).UnixMilli())
		default:
			t.Errorf("unexpected audit cursor %q", params.Get("after"))
		}
	})
	out := t.TempDir()
	args := []string{"--types=audit,issue", "--enterprise=acme-inc", "--org=acme", "--org=acme-labs"}
	first := runCollection(t, t.Context(), out, factory, args...)
	if first.err != nil || graph.Load() != 2 || audit.Load() != 2 || memberIssues.Load() != 1 || repoIssues.Load() != 1 ||
		first.manifest.Counts["issue_opened"] != 1 ||
		!slices.Equal(first.manifest.ExpandedOrganizations, []string{"acme"}) ||
		first.manifest.AuditActionCounts["issues.open"] != 1 || first.manifest.Counts["audit"] != 1 ||
		!strings.Contains(strings.Join(first.manifest.Caveats, " "), "partial due to missing GitHub SSO") {
		t.Fatalf("collection error = %v, manifest = %+v", first.err, first.manifest)
	}
	for _, forbidden := range []string{"hashed_token", "token_id", "authorization", "security_header", "fixture"} {
		if strings.Contains(strings.ToLower(string(first.activities)), forbidden) {
			t.Errorf("credential field %q in output", forbidden)
		}
	}
	if !strings.Contains(string(first.activities), `"id":"audit:start"`) ||
		!strings.Contains(string(first.activities), `"nested":[{"number":7}]`) {
		t.Fatalf("unexpected normalized audit event: %s", first.activities)
	}
	readIndex := func() []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(first.dir, "index.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	firstIndex := readIndex()
	resume := runCollection(t, t.Context(), out, func(io.Writer) (*ghclient.Client, error) {
		t.Fatal("completed enterprise run made an API call")
		return nil, nil
	}, args...)
	if resume.err != nil || !strings.Contains(strings.Join(resume.manifest.Caveats, " "), "partial due to missing GitHub SSO") ||
		!bytes.Equal(first.activities, resume.activities) || !bytes.Equal(firstIndex, readIndex()) {
		t.Fatal("enterprise resume did not preserve output or partial-results caveat")
	}
	forced := runCollection(t, t.Context(), out, factory, append(args, "--force")...)
	if forced.err != nil || graph.Load() != 4 || audit.Load() != 4 ||
		!bytes.Equal(first.activities, forced.activities) || !bytes.Equal(firstIndex, readIndex()) {
		t.Fatal("force did not reproduce enterprise activity and index bytes")
	}
}

func TestEnterpriseExpansionFailureAndAuditPermissions(t *testing.T) {
	const authorization = "https://github.com/orgs/acme/sso?authorization_request=example"
	factory := testAPIFactory(t, func(w http.ResponseWriter, r *http.Request, query string) {
		switch r.URL.Path {
		case "/graphql":
			if query != "" {
				fixtureItem(w, query)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		case "/enterprises/acme-inc/audit-log":
			w.WriteHeader(http.StatusNotFound)
		case "/orgs/acme/audit-log":
			w.Header().Set("X-GitHub-SSO", "required; url="+authorization)
			w.WriteHeader(http.StatusForbidden)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusForbidden)
		}
	})
	out := t.TempDir()
	command := newActivityCollectCommand("test", factory)
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)
	command.SilenceErrors, command.SilenceUsage = true, true
	command.SetArgs([]string{"--enterprise=acme-inc", "--types=audit", "--user=octocat",
		"--from=2026-10-01", "--to=2026-10-02", "--out=" + out})
	err := command.ExecuteContext(t.Context())
	if ExitCode(err) != 1 || !strings.Contains(err.Error(), "Specify --org") {
		t.Fatalf("enterprise-only error = %v", err)
	}
	result := runCollection(t, t.Context(), out, factory, "--types=audit,issue", "--enterprise=acme-inc", "--org=acme")
	if ExitCode(result.err) != 0 || len(result.manifest.Skipped) != 3 ||
		result.manifest.Counts["issue_opened"] != 1 || result.manifest.Status != "complete" ||
		!strings.Contains(result.stderr, "Warning:") || !strings.Contains(result.stderr, authorization) {
		t.Fatalf("fallback result = %+v", result)
	}
	for i, word := range []string{"read:enterprise", "read:audit_log", authorization} {
		if !strings.Contains(result.manifest.Skipped[i].Hint, word) {
			t.Errorf("skip %d missing remedy", i)
		}
	}
}

func TestEnterpriseDryRunDoesNotOpenAPI(t *testing.T) {
	var stdout bytes.Buffer
	command := newActivityCollectCommand("test", func(io.Writer) (*ghclient.Client, error) {
		t.Fatal("dry-run opened API client")
		return nil, nil
	})
	out := t.TempDir()
	command.SetOut(&stdout)
	command.SetArgs([]string{"--enterprise=acme-inc", "--types=audit", "--user=octocat",
		"--from=2026-10-01", "--to=2026-10-02", "--out=" + out, "--dry-run"})
	if err := command.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "will be expanded into organizations at run time") ||
		!strings.Contains(stdout.String(), "audit enterprise:acme-inc") {
		t.Fatalf("dry-run output = %s", &stdout)
	}
	entries, err := os.ReadDir(out)
	if err != nil || len(entries) != 0 {
		t.Fatalf("dry-run output directory is not empty: %v", err)
	}
}

func TestRepositoryOnlyAuditReportsScopeCaveat(t *testing.T) {
	run := runCollection(t, t.Context(), t.TempDir(), func(io.Writer) (*ghclient.Client, error) {
		t.Fatal("repository-only audit opened an API client")
		return nil, nil
	}, "--types=audit")
	if run.err != nil || run.manifest.Counts["audit"] != 0 || len(run.manifest.Tasks) != 0 ||
		run.manifest.ExpandedOrganizations == nil || run.manifest.AuditActionCounts == nil ||
		!strings.Contains(strings.Join(run.manifest.Caveats, " "), "Repository scopes do not provide audit logs") {
		t.Fatalf("repository-only audit manifest: %+v, error: %v", run.manifest, run.err)
	}
}
