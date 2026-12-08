package collect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/codenote-net/gh-gemba/internal/activity"
	"github.com/codenote-net/gh-gemba/internal/activity/normalize"
)

func (c *Collector) audit(ctx context.Context, task activity.SearchTask) ([]activity.Activity, error) {
	path, source := "/orgs/"+url.PathEscape(task.Org)+"/audit-log", "rest.org.audit_log"
	if task.Enterprise != "" {
		path, source = "/enterprises/"+url.PathEscape(task.Enterprise)+"/audit-log", "rest.enterprise.audit_log"
	}
	from, to := task.From.UTC().Truncate(time.Second), task.To.UTC()
	if rounded := to.Truncate(time.Second); !rounded.Equal(to) {
		to = rounded.Add(time.Second)
	}
	phrase := fmt.Sprintf("actor:%s created:%s..%s", task.User, from.Format(time.RFC3339), to.Format(time.RFC3339))
	if !task.AuditIncludeWorkflows {
		phrase += " -action:workflows"
	}
	query := url.Values{"phrase": {phrase}, "per_page": {"100"}, "include": {"web"}}
	var events []activity.Activity
	var oldest time.Time
	err := c.client.PaginateREST(ctx, path+"?"+query.Encode(), func(raw json.RawMessage, _ http.Header) error {
		var page []json.RawMessage
		if err := json.Unmarshal(raw, &page); err != nil {
			return errors.New("invalid audit log page")
		}
		for _, row := range page {
			if !task.AuditIncludeWorkflows {
				var action struct{ Action string }
				if err := json.Unmarshal(row, &action); err != nil {
					return errors.New("invalid audit event action")
				}
				if strings.HasPrefix(action.Action, "workflows.") {
					continue
				}
			}
			event, err := normalize.Audit(row, source)
			if err != nil {
				return err
			}
			if oldest.IsZero() || event.OccurredAt.Before(oldest) {
				oldest = event.OccurredAt
			}
			if inPeriod(event.OccurredAt, task) && strings.EqualFold(event.Actor, task.User) {
				events = append(events, event)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if task.From.Before(c.now.AddDate(0, 0, -180)) {
		note := "Audit log scope " + task.Scope() + " starts before the 180-day web event retention window. "
		if oldest.IsZero() {
			note += "No events were retrieved."
		} else {
			note += "Oldest retrieved event: " + oldest.Format(time.RFC3339Nano) + "."
		}
		return events, &CoverageGap{Reason: note}
	}
	return events, nil
}
