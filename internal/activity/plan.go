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

// SearchTask collects authored items of one type from a repository and interval.
type SearchTask struct {
	ID   string
	Type string
	Repo string
	User string
	From time.Time
	To   time.Time
}

// PlanAuthored builds stable tasks and canonicalizes the collection parameters.
func PlanAuthored(params Params) (Params, []SearchTask, error) {
	if params.Enterprise != "" || len(params.Orgs) > 0 {
		return Params{}, nil, errors.New("organization and enterprise scopes are not supported yet")
	}
	params.User = strings.ToLower(strings.TrimSpace(params.User))
	if !loginPattern.MatchString(params.User) {
		return Params{}, nil, errors.New("--user requires a GitHub login")
	}
	if params.From.IsZero() || !params.From.Before(params.To) {
		return Params{}, nil, errors.New("--from must be earlier than --to")
	}
	params.From, params.To = params.From.UTC(), params.To.UTC()
	if len(params.Repos) == 0 {
		return Params{}, nil, errors.New("at least one --repo is required")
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
	params.Orgs = []string{}
	if params.Types == nil {
		params.Types = []string{"pr", "issue"}
	} else if len(params.Types) == 0 {
		return Params{}, nil, errors.New("--types requires pr or issue")
	}
	params.Types = slices.Clone(params.Types)
	for _, kind := range params.Types {
		if kind != "pr" && kind != "issue" {
			return Params{}, nil, fmt.Errorf("activity type %q is not supported yet; supported types are pr and issue", kind)
		}
	}
	slices.Sort(params.Types)
	params.Types = slices.Compact(params.Types)

	tasks := make([]SearchTask, 0, len(params.Types)*len(params.Repos))
	for _, repo := range params.Repos {
		for _, kind := range params.Types {
			window := params.From.Format(time.RFC3339Nano) + ".." + params.To.Format(time.RFC3339Nano)
			key := strings.Join([]string{kind, params.User, repo, window}, "\x00")
			hash := sha256.Sum256([]byte(key))
			tasks = append(tasks, SearchTask{
				ID:   fmt.Sprintf("search.%s.author:%s:%x", kind, repo, hash[:12]),
				Type: kind, Repo: repo, User: params.User, From: params.From, To: params.To,
			})
		}
	}
	return params, tasks, nil
}
