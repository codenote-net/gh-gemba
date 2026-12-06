package collect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/codenote-net/gh-gemba/internal/activity"
	"github.com/codenote-net/gh-gemba/internal/activity/normalize"
	"github.com/codenote-net/gh-gemba/internal/ghclient"
)

type commitRecord struct {
	data    normalize.CommitData
	url     string
	sources []string
}

func (c *Collector) commits(ctx context.Context, task activity.SearchTask) ([]activity.Activity, error) {
	prs, err := c.candidateSearch(ctx, task, "type:pr author:"+task.User, true)
	if err != nil {
		return nil, err
	}
	repos := make(map[string]struct{})
	if task.Repo != "" {
		repos[task.Repo] = struct{}{}
	}
	for repo := range c.repositories {
		if task.IncludesRepo(repo) {
			repos[repo] = struct{}{}
		}
	}
	var coverage []string
	if task.Org != "" {
		limitations, err := c.discoverCommitRepos(ctx, task, repos)
		if err != nil {
			return nil, err
		}
		coverage = append(coverage, limitations...)
	}

	byRepo := make(map[string]map[string]commitRecord)
	for _, pr := range prs {
		if pr.Typename != "PullRequest" || !inPeriod(pr.UpdatedAt, task) || !strings.EqualFold(pr.Author.Login, task.User) {
			continue
		}
		repo := strings.ToLower(pr.Repository.NameWithOwner)
		repos[repo] = struct{}{}
		records, err := c.loadPRCommits(ctx, task, pr)
		if err != nil {
			return nil, err
		}
		for _, record := range records {
			mergeCommit(byRepo, repo, record)
		}
	}
	var events []activity.Activity
	names := make([]string, 0, len(repos))
	for repo := range repos {
		names = append(names, repo)
	}
	slices.Sort(names)
	var denied error
	for _, repo := range names {
		records, err := c.loadDefaultCommits(ctx, task, repo, byRepo[repo])
		if err != nil {
			var skip *ghclient.SkipError
			if !errors.As(err, &skip) {
				return nil, err
			}
			denied = errors.Join(denied, fmt.Errorf("%s: %w", repo, skip))
		}
		for _, record := range records {
			mergeCommit(byRepo, repo, record)
		}
		for _, record := range byRepo[repo] {
			event, err := normalize.Commit(repo, task.User, record.url, record.data, record.sources)
			if err != nil {
				return nil, err
			}
			events = append(events, event)
		}
	}
	slices.SortFunc(events, func(a, b activity.Activity) int { return strings.Compare(a.ID, b.ID) })
	if denied != nil {
		if len(events) == 0 {
			return nil, denied
		}
		coverage = append(coverage, "Commit listing inaccessible for one or more discovered repositories: "+denied.Error())
	}
	if len(coverage) > 0 {
		return events, &CoverageGap{Reason: strings.Join(coverage, " | ")}
	}
	return events, nil
}

func mergeCommit(all map[string]map[string]commitRecord, repo string, record commitRecord) {
	records := all[repo]
	if records == nil {
		records = make(map[string]commitRecord)
		all[repo] = records
	}
	previous, ok := records[record.data.SHA]
	if !ok {
		records[record.data.SHA] = record
		return
	}
	if previous.data.PRNumber == 0 || (record.data.PRNumber != 0 && record.data.PRNumber < previous.data.PRNumber) {
		previous.data.PRNumber = record.data.PRNumber
	}
	previous.sources = append(previous.sources, record.sources...)
	slices.Sort(previous.sources)
	previous.sources = slices.Compact(previous.sources)
	records[record.data.SHA] = previous
}

type graphCommit struct {
	OID, Message, URL           string
	AuthoredDate, CommittedDate time.Time
	Additions, Deletions        int
	Author                      struct{ User struct{ Login string } }
}

func (c *Collector) loadPRCommits(ctx context.Context, task activity.SearchTask, pr normalize.SearchNode) ([]commitRecord, error) {
	if cached, ok := c.prCommits[pr.ID]; ok {
		return cached, nil
	}
	var records []commitRecord
	err := nodePages(ctx, c.client, pr.ID, "PullRequest", "commits",
		"commit { oid message url authoredDate committedDate additions deletions author { user { login } } }", "",
		func(node struct{ Commit graphCommit }) {
			g := node.Commit
			if g.OID != "" && strings.EqualFold(g.Author.User.Login, task.User) && inPeriod(g.CommittedDate, task) {
				records = append(records, commitRecord{url: g.URL, sources: []string{"graphql.pull_request.commits"},
					data: normalize.CommitData{SHA: g.OID, Message: g.Message, AuthoredAt: g.AuthoredDate, CommittedAt: g.CommittedDate,
						Additions: g.Additions, Deletions: g.Deletions, PRNumber: pr.Number}})
			}
		})
	if err == nil {
		c.prCommits[pr.ID] = records
	}
	return records, err
}

type restCommit struct {
	SHA    string
	URL    string `json:"html_url"`
	Commit struct {
		Message   string
		Author    struct{ Date time.Time }
		Committer struct{ Date time.Time }
	}
}

func (c *Collector) loadDefaultCommits(ctx context.Context, task activity.SearchTask, repo string, known map[string]commitRecord) ([]commitRecord, error) {
	if cached, ok := c.defaultBranch[repo]; ok {
		return cached, nil
	}
	values := url.Values{
		"author": {task.User}, "since": {task.From.Truncate(time.Second).Format(time.RFC3339)},
		"until": {lastSecond(task.To).Format(time.RFC3339)}, "per_page": {"100"},
	}
	var records []commitRecord
	seen := make(map[string]bool)
	err := c.client.PaginateREST(ctx, "/repos/"+repo+"/commits?"+values.Encode(), func(page json.RawMessage, _ http.Header) error {
		var commits []restCommit
		if err := json.Unmarshal(page, &commits); err != nil {
			return errors.New("invalid GitHub commit listing")
		}
		for _, commit := range commits {
			if commit.SHA == "" || !inPeriod(commit.Commit.Committer.Date, task) || seen[commit.SHA] {
				continue
			}
			seen[commit.SHA] = true
			records = append(records, commitRecord{url: commit.URL, sources: []string{"rest.repository.commits"},
				data: normalize.CommitData{SHA: commit.SHA, Message: commit.Commit.Message, AuthoredAt: commit.Commit.Author.Date,
					CommittedAt: commit.Commit.Committer.Date}})
		}
		return nil
	})
	if err != nil {
		// GitHub returns 409 when a repository has no commits.
		var status *ghclient.HTTPError
		if errors.As(err, &status) && status.StatusCode == http.StatusConflict {
			c.defaultBranch[repo] = nil
			return nil, nil
		}
		return nil, err
	}
	var pending []*commitRecord
	for i := range records {
		r := &records[i]
		if previous, ok := known[r.data.SHA]; ok {
			r.data.Additions, r.data.Deletions = previous.data.Additions, previous.data.Deletions
		} else {
			pending = append(pending, r)
		}
	}
	for batch := range slices.Chunk(pending, 50) {
		if err := c.commitStats(ctx, repo, batch); err != nil {
			return nil, err
		}
	}
	c.defaultBranch[repo] = records
	return records, nil
}

func (c *Collector) commitStats(ctx context.Context, repo string, batch []*commitRecord) error {
	var fields strings.Builder
	for i, record := range batch {
		fmt.Fprintf(&fields, "c%d: object(oid:%s) { ... on Commit { additions deletions } }\n", i, strconv.Quote(record.data.SHA))
	}
	query := `query($owner:String!, $repo:String!) { repository(owner:$owner,name:$repo) { ` + fields.String() + ` } rateLimit { cost remaining resetAt } }`
	owner, name, _ := strings.Cut(repo, "/")
	var reply struct {
		Repository map[string]*struct{ Additions, Deletions int }
	}
	if err := c.client.GraphQL(ctx, query, map[string]any{"owner": owner, "repo": name}, &reply); err != nil {
		return err
	}
	for i, record := range batch {
		stats := reply.Repository[fmt.Sprintf("c%d", i)]
		if stats == nil {
			return errors.New("GitHub returned incomplete commit statistics")
		}
		record.data.Additions, record.data.Deletions = stats.Additions, stats.Deletions
	}
	return nil
}

// CoverageGap reports an incomplete source alongside usable results.
type CoverageGap struct{ Reason string }

func (e *CoverageGap) Error() string { return e.Reason }
