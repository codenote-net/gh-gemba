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

// SearchTask collects authored items of one type from a repository and interval.
type SearchTask struct {
	ID   string
	Type string
	Repo string
	Org  string
	User string
	From time.Time
	To   time.Time
}

// Plan builds stable tasks and canonicalizes the collection parameters.
func Plan(params Params) (Params, []SearchTask, error) {
	if params.Enterprise != "" {
		return Params{}, nil, errors.New("enterprise scope is not supported yet")
	}
	params.User = strings.ToLower(strings.TrimSpace(params.User))
	if !loginPattern.MatchString(params.User) {
		return Params{}, nil, errors.New("--user requires a GitHub login")
	}
	if params.From.IsZero() || !params.From.Before(params.To) {
		return Params{}, nil, errors.New("--from must be earlier than --to")
	}
	params.From, params.To = params.From.UTC(), params.To.UTC()
	if len(params.Repos) == 0 && len(params.Orgs) == 0 {
		return Params{}, nil, errors.New("at least one --repo or --org is required")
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
		params.Types = []string{"pr", "issue", "review", "comment", "commit"}
	} else if len(params.Types) == 0 {
		return Params{}, nil, errors.New("--types requires at least one activity type")
	}
	params.Types = slices.Clone(params.Types)
	for _, kind := range params.Types {
		if !slices.Contains([]string{"pr", "issue", "review", "comment", "commit"}, kind) {
			return Params{}, nil, fmt.Errorf("activity type %q is not supported yet; supported types are pr, issue, review, comment, and commit", kind)
		}
	}
	slices.Sort(params.Types)
	params.Types = slices.Compact(params.Types)

	tasks := make([]SearchTask, 0, len(params.Types)*(len(params.Repos)+len(params.Orgs)))
	window := params.From.Format(time.RFC3339Nano) + ".." + params.To.Format(time.RFC3339Nano)
	add := func(kind, repo, org string) {
		task := SearchTask{Type: kind, Repo: repo, Org: org, User: params.User, From: params.From, To: params.To}
		key := strings.Join([]string{kind, params.User, task.Scope(), window}, "\x00")
		hash := sha256.Sum256([]byte(key))
		task.ID = fmt.Sprintf("%s:%s:%x", kind, task.Scope(), hash[:12])
		tasks = append(tasks, task)
	}
	// Finish opening searches before discovering commit repositories.
	for _, kind := range []string{"issue", "pr", "review", "comment", "commit"} {
		if !slices.Contains(params.Types, kind) {
			continue
		}
		for _, repo := range params.Repos {
			add(kind, repo, "")
		}
		for _, org := range params.Orgs {
			add(kind, "", org)
		}
	}
	return params, tasks, nil
}

// Scope returns the GitHub search scope for this task.
func (t SearchTask) Scope() string {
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
	case t.Type == "commit" || t.Type == "comment":
		return 2
	default:
		return 1
	}
}
