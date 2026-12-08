package collect

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/codenote-net/gh-gemba/internal/activity"
)

func TestAuditRetentionCaveatUsesOldestRetrievedTime(t *testing.T) {
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	oldest := from.Add(72 * time.Hour)
	client := localClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/orgs/acme/audit-log" {
			t.Errorf("unexpected audit request: %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `[{"_document_id":"new","@timestamp":%d,"actor":"octocat","action":"issues.open"},{"_document_id":"old","@timestamp":%d,"actor":"octocat","action":"issues.open"}]`,
			oldest.Add(time.Hour).UnixMilli(), oldest.UnixMilli())
	})
	collector := New(client, nil, from.AddDate(0, 0, 181))
	events, err := collector.Run(t.Context(), activity.SearchTask{
		Type: "audit", Org: "acme", User: "octocat", From: from, To: oldest.AddDate(0, 0, 1),
	})
	var gap *CoverageGap
	if !errors.As(err, &gap) || !strings.Contains(gap.Reason, "Oldest retrieved event: 2026-01-04T00:00:00Z") || len(events) != 2 {
		t.Fatalf("events=%d, caveat=%v", len(events), err)
	}
}
