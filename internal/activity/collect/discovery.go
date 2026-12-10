package collect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/codenote-net/gh-gemba/internal/activity"
)

func (c *Collector) discoverCommitRepos(ctx context.Context, task activity.SearchTask, repos map[string]struct{}) ([]string, error) {
	var org struct{ Organization *struct{ ID string } }
	if err := c.client.GraphQL(ctx,
		`query($login:String!) { organization(login:$login) { id } rateLimit { cost remaining resetAt } }`,
		map[string]any{"login": task.Org}, &org); err != nil {
		return nil, err
	}
	if org.Organization == nil || org.Organization.ID == "" {
		return nil, errors.New("GitHub organization was not found")
	}
	var limitations []string
	for start := task.From; start.Before(task.To); {
		end := start.Add(activity.ContributionWindow)
		if end.After(task.To) {
			end = task.To
		}
		if err := c.contributionRepos(ctx, task, org.Organization.ID, start, end, repos, &limitations); err != nil {
			return nil, err
		}
		start = end
	}
	start := time.Date(task.From.Year(), task.From.Month(), task.From.Day(), 0, 0, 0, 0, time.UTC)
	last := lastSecond(task.To)
	end := time.Date(last.Year(), last.Month(), last.Day(), 0, 0, 0, 0, time.UTC)
	err := c.searchCommitRepos(ctx, task, start, end, repos, &limitations)
	return limitations, err
}

func (c *Collector) contributionRepos(ctx context.Context, task activity.SearchTask, orgID string, from, to time.Time, repos map[string]struct{}, limitations *[]string) error {
	const query = `query($login:String!, $organization:ID!, $from:DateTime!, $to:DateTime!) {
		user(login:$login) { contributionsCollection(organizationID:$organization,from:$from,to:$to) {
			totalRepositoriesWithContributedCommits
			commitContributionsByRepository(maxRepositories:100) { repository { nameWithOwner } }
		} }
		rateLimit { cost remaining resetAt }
	}`
	var reply struct {
		User *struct {
			ContributionsCollection struct {
				TotalRepositoriesWithContributedCommits int
				CommitContributionsByRepository         []struct {
					Repository struct{ NameWithOwner string }
				}
			}
		}
	}
	err := c.client.GraphQL(ctx, query, map[string]any{
		"login": task.User, "organization": orgID, "from": from, "to": to,
	}, &reply)
	if err != nil {
		return err
	}
	if reply.User == nil {
		return errors.New("GitHub user was not found")
	}
	found := reply.User.ContributionsCollection
	for _, entry := range found.CommitContributionsByRepository {
		c.addScopedRepo(task, repos, entry.Repository.NameWithOwner)
	}
	if len(found.CommitContributionsByRepository) >= found.TotalRepositoriesWithContributedCommits {
		return nil
	}
	if to.Sub(from) <= time.Second {
		*limitations = append(*limitations, "Commit contribution repository limit exceeded near "+from.Format(time.RFC3339))
		return nil
	}
	mid := from.Add(to.Sub(from) / 2).Truncate(time.Second)
	if !mid.After(from) {
		mid = from.Truncate(time.Second).Add(time.Second)
	}
	if err := c.contributionRepos(ctx, task, orgID, from, mid, repos, limitations); err != nil {
		return err
	}
	return c.contributionRepos(ctx, task, orgID, mid, to, repos, limitations)
}

func (c *Collector) searchCommitRepos(ctx context.Context, task activity.SearchTask, from, to time.Time, repos map[string]struct{}, limitations *[]string) error {
	query := fmt.Sprintf("author:%s %s committer-date:%s..%s", task.User, task.Scope(),
		from.Format(time.DateOnly), to.Format(time.DateOnly))
	path := "/search/commits?" + url.Values{"q": {query}, "per_page": {"100"}}.Encode()
	err := c.client.PaginateREST(ctx, path, func(data json.RawMessage, _ http.Header) error {
		var result struct {
			TotalCount int  `json:"total_count"`
			Incomplete bool `json:"incomplete_results"`
			Items      []struct {
				Repository struct {
					Name string `json:"full_name"`
				}
			}
		}
		if err := json.Unmarshal(data, &result); err != nil {
			return errors.New("invalid GitHub commit search response")
		}
		for _, item := range result.Items {
			c.addScopedRepo(task, repos, item.Repository.Name)
		}
		if result.TotalCount > searchLimit || result.Incomplete {
			return errOverSearchLimit
		}
		return nil
	})
	if !errors.Is(err, errOverSearchLimit) {
		return err
	}
	if !from.Before(to) {
		*limitations = append(*limitations, "Commit search results exceed available coverage on "+from.Format(time.DateOnly))
		return nil
	}
	days := int(to.Sub(from) / (24 * time.Hour))
	mid := from.AddDate(0, 0, days/2)
	if err := c.searchCommitRepos(ctx, task, from, mid, repos, limitations); err != nil {
		return err
	}
	return c.searchCommitRepos(ctx, task, mid.AddDate(0, 0, 1), to, repos, limitations)
}

func (c *Collector) addScopedRepo(task activity.SearchTask, repos map[string]struct{}, repo string) {
	if repo != "" && task.IncludesRepo(repo) {
		repos[c.rememberRepository(repo)] = struct{}{}
	}
}
