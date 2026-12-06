package activity

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPlanAuthoredStableProduct(t *testing.T) {
	from := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	params := Params{User: "Octocat", From: from, To: from.Add(time.Hour), Repos: []string{"Acme/Web", "acme/api", "acme/web"}}
	canonical, tasks, err := PlanAuthored(params)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(canonical.Repos, []string{"acme/api", "acme/web"}) ||
		!slices.Equal(canonical.Types, []string{"issue", "pr"}) || len(tasks) != 4 {
		t.Fatalf("params = %+v, tasks = %+v", canonical, tasks)
	}
	for i, task := range tasks {
		if task.ID == "" || task.Type != canonical.Types[i%2] || task.Repo != canonical.Repos[i/2] {
			t.Fatalf("task %d = %+v", i, task)
		}
	}
	params.Repos = []string{"acme/api", "acme/web"}
	params.Types = []string{"pr", "issue", "pr"}
	params.From = params.From.In(time.FixedZone("offset", 9*60*60))
	_, reordered, err := PlanAuthored(params)
	if err != nil || !slices.Equal(tasks, reordered) {
		t.Fatalf("reordered plan = %+v, %v", reordered, err)
	}
	params.To = params.To.Add(time.Nanosecond)
	_, different, err := PlanAuthored(params)
	if err != nil || tasks[0].ID == different[0].ID {
		t.Fatalf("different interval plan = %+v, %v", different, err)
	}
}

func TestPlanAuthoredRejectsUnsupportedInputs(t *testing.T) {
	from := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		update func(*Params)
		want   string
	}{
		{func(p *Params) { p.Orgs = []string{"acme"} }, "not supported yet"},
		{func(p *Params) { p.Enterprise = "acme-inc" }, "not supported yet"},
		{func(p *Params) { p.Types = []string{"pr", "review"} }, "review"},
		{func(p *Params) { p.Types = []string{} }, "--types requires"},
		{func(p *Params) { p.Repos = nil }, "--repo is required"},
		{func(p *Params) { p.Repos = []string{"acme/api is:private"} }, "owner/repo"},
		{func(p *Params) { p.User = "octocat repo:acme/api" }, "GitHub login"},
	}
	for _, test := range tests {
		params := Params{User: "octocat", From: from, To: from.Add(time.Hour), Repos: []string{"acme/api"}}
		test.update(&params)
		if _, _, err := PlanAuthored(params); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("got %v, want %q", err, test.want)
		}
	}
}
