package activity

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

var (
	loginPattern = regexp.MustCompile(`^[a-z0-9_-]+$`)
	repoPattern  = regexp.MustCompile(`^[a-z0-9_.-]+$`)
)

// ContributionWindow stays within GitHub's one-year contributions limit.
const ContributionWindow = 365 * 24 * time.Hour

// SearchTask collects one activity type within a scope and interval.
type SearchTask struct {
	ID                    string
	Type                  string
	Repo                  string
	Org                   string
	Enterprise            string
	User                  string
	From                  time.Time
	To                    time.Time
	AuditIncludeWorkflows bool
}

// Plan builds stable tasks and canonicalizes the collection parameters.
func Plan(params Params) (Params, []SearchTask, error) {
	params.Enterprise = strings.ToLower(strings.TrimSpace(params.Enterprise))
	if params.Enterprise != "" && !loginPattern.MatchString(params.Enterprise) {
		return Params{}, nil, errors.New("--enterprise requires an enterprise slug")
	}
	params.User = strings.ToLower(strings.TrimSpace(params.User))
	if !loginPattern.MatchString(params.User) {
		return Params{}, nil, errors.New("--user requires a GitHub login")
	}
	if params.From.IsZero() || !params.From.Before(params.To) {
		return Params{}, nil, errors.New("--from must be earlier than --to")
	}
	params.From, params.To = params.From.UTC(), params.To.UTC()
	if len(params.Repos) == 0 && len(params.Orgs) == 0 && params.Enterprise == "" {
		return Params{}, nil, errors.New("at least one --repo or --org or --enterprise is required")
	}
	repos := make([]string, 0, len(params.Repos))
	for _, name := range params.Repos {
		name = strings.ToLower(strings.TrimSpace(name))
		owner, repo, ok := strings.Cut(name, "/")
		if !ok || !loginPattern.MatchString(owner) || !repoPattern.MatchString(repo) || repo == "." || repo == ".." {
			return Params{}, nil, errors.New("--repo requires owner/repo format")
		}
		repos = append(repos, name)
	}
	slices.Sort(repos)
	params.Repos = slices.Compact(repos)
	orgs := make([]string, 0, len(params.Orgs))
	for _, name := range params.Orgs {
		name = strings.ToLower(strings.TrimSpace(name))
		if !loginPattern.MatchString(name) {
			return Params{}, nil, errors.New("--org requires an organization login")
		}
		orgs = append(orgs, name)
	}
	slices.Sort(orgs)
	params.Orgs = slices.Compact(orgs)
	if params.Types == nil {
		params.Types = SupportedTypes()
	} else if len(params.Types) == 0 {
		return Params{}, nil, errors.New("--types requires at least one activity type")
	}
	params.Types = slices.Clone(params.Types)
	for _, kind := range params.Types {
		if !slices.Contains(supportedTypes, kind) {
			return Params{}, nil, fmt.Errorf("activity type %q is not supported yet; supported types are %s", kind, strings.Join(supportedTypes, ", "))
		}
	}
	slices.Sort(params.Types)
	params.Types = slices.Compact(params.Types)

	return params, Tasks(params, nil), nil
}

var supportedTypes = []string{"pr", "issue", "review", "comment", "commit", "discussion", "audit"}

// SupportedTypes returns the activity types enabled by default.
func SupportedTypes() []string { return slices.Clone(supportedTypes) }

// Tasks plans the original scopes and any expanded organizations.
func Tasks(params Params, expanded []string) []SearchTask {
	orgs := append(slices.Clone(params.Orgs), expanded...)
	slices.Sort(orgs)
	orgs = slices.Compact(orgs)
	tasks := make([]SearchTask, 0, len(params.Types)*(len(params.Repos)+len(orgs)))
	window := params.From.Format(time.RFC3339Nano) + ".." + params.To.Format(time.RFC3339Nano)
	add := func(kind, repo, org, enterprise string) {
		task := SearchTask{Type: kind, Repo: repo, Org: org, Enterprise: enterprise, User: params.User, From: params.From, To: params.To}
		task.AuditIncludeWorkflows = kind == "audit" && params.AuditIncludeWorkflows
		key := strings.Join([]string{kind, params.User, task.Scope(), window}, "\x00")
		hash := sha256.Sum256([]byte(key))
		task.ID = fmt.Sprintf("%s:%s:%x", kind, task.Scope(), hash[:12])
		tasks = append(tasks, task)
	}
	// Finish opening searches before discovering commit repositories.
	for _, kind := range []string{"issue", "pr", "review", "comment", "commit", "discussion", "audit"} {
		if !slices.Contains(params.Types, kind) {
			continue
		}
		if kind == "audit" {
			if params.Enterprise != "" {
				add(kind, "", "", params.Enterprise)
			}
			for _, org := range params.Orgs {
				if !slices.Contains(expanded, org) {
					add(kind, "", org, "")
				}
			}
			continue
		}
		for _, repo := range params.Repos {
			add(kind, repo, "", "")
		}
		for _, org := range orgs {
			add(kind, "", org, "")
		}
	}
	return tasks
}

// Scope returns the GitHub search scope for this task.
func (t SearchTask) Scope() string {
	if t.Enterprise != "" {
		return "enterprise:" + t.Enterprise
	}
	if t.Org != "" {
		return "org:" + t.Org
	}
	return "repo:" + t.Repo
}

// IncludesRepo reports whether a repository belongs to the task's scope.
func (t SearchTask) IncludesRepo(repo string) bool {
	if t.Org != "" {
		owner, _, ok := strings.Cut(repo, "/")
		return ok && strings.EqualFold(owner, t.Org)
	}
	return strings.EqualFold(repo, t.Repo)
}

// MinimumRequests is a per-task lower estimate before results and cache reuse.
func (t SearchTask) MinimumRequests() int {
	switch {
	case t.Type == "commit" && t.Org != "":
		minimum := 3
		for start := t.From; start.Before(t.To); start = start.Add(ContributionWindow) {
			minimum++
		}
		return minimum
	case t.Type == "commit" || t.Type == "comment" || t.Type == "discussion":
		return 2
	default:
		return 1
	}
}
