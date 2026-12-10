package collect

import (
	"cmp"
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
	prs, err := c.candidateSearch(ctx, task, "type:pr author:"+task.User)
	if err != nil {
		return nil, err
	}
	repos := make(map[string]struct{})
	if task.Repo != "" {
		repos[strings.ToLower(task.Repo)] = struct{}{}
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
		if pr.Typename != "PullRequest" || !strings.EqualFold(pr.Author.Login, task.User) {
			continue
		}
		repo := c.rememberRepository(pr.Repository.NameWithOwner)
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
		name := cmp.Or(c.repositoryNames[repo], repo)
		for _, record := range byRepo[repo] {
			event, err := normalize.Commit(name, task.User, record.url, record.data, record.sources)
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
		if err := c.commitMetadata(ctx, repo, batch); err != nil {
			return nil, err
		}
	}
	c.defaultBranch[repo] = records
	return records, nil
}

func (c *Collector) commitMetadata(ctx context.Context, repo string, batch []*commitRecord) error {
	var fields strings.Builder
	for i, record := range batch {
		fmt.Fprintf(&fields, `c%d: object(oid:%s) { ... on Commit {
			additions deletions
			associatedPullRequests(first:10) {
				pageInfo { hasNextPage }
				nodes { number merged baseRefName repository { nameWithOwner } mergeCommit { oid } }
			}
		} }
`, i, strconv.Quote(record.data.SHA))
	}
	query := `query($owner:String!, $repo:String!) { repository(owner:$owner,name:$repo) {
		nameWithOwner
		defaultBranchRef { name }
		` + fields.String() + ` } rateLimit { cost remaining resetAt } }`
	owner, name, _ := strings.Cut(repo, "/")
	var reply struct{ Repository map[string]json.RawMessage }
	err := c.client.GraphQL(ctx, query, map[string]any{"owner": owner, "repo": name}, &reply)
	unavailable := make(map[string]bool)
	if err != nil {
		var partial *ghclient.GraphQLError
		if !errors.As(err, &partial) || !partial.Partial || len(partial.Fields) == 0 {
			return err
		}
		for _, field := range partial.Fields {
			if len(field.Path) < 3 || field.Path[0] != "repository" || field.Path[2] != "associatedPullRequests" {
				return err
			}
			alias, ok := field.Path[1].(string)
			if !ok {
				return err
			}
			unavailable[alias] = true
		}
	}
	if raw := reply.Repository["nameWithOwner"]; len(raw) != 0 {
		var name string
		if err := json.Unmarshal(raw, &name); err != nil {
			return err
		}
		if strings.EqualFold(name, repo) {
			c.rememberRepository(name)
		}
	}
	var branch struct{ Name string }
	if raw := reply.Repository["defaultBranchRef"]; len(raw) != 0 {
		if err := json.Unmarshal(raw, &branch); err != nil {
			return err
		}
	}
	for i, record := range batch {
		alias := fmt.Sprintf("c%d", i)
		var stats *struct {
			Additions, Deletions   int
			AssociatedPullRequests *connection[mergePullRequest]
		}
		if raw := reply.Repository[alias]; len(raw) == 0 || json.Unmarshal(raw, &stats) != nil || stats == nil {
			return errors.New("GitHub returned incomplete commit statistics")
		}
		record.data.Additions, record.data.Deletions = stats.Additions, stats.Deletions
		if !unavailable[alias] {
			record.data.MergePRNumber = mergePRNumber(repo, branch.Name, record.data.SHA, stats.AssociatedPullRequests)
		}
	}
	return nil
}

type mergePullRequest struct {
	Number      int
	Merged      bool
	BaseRefName string
	Repository  struct{ NameWithOwner string }
	MergeCommit *struct{ OID string }
}

func mergePRNumber(repo, branch, sha string, associated *connection[mergePullRequest]) int {
	if branch == "" || associated == nil || associated.PageInfo.HasNextPage {
		return 0
	}
	var eligible, exact int
	for _, pr := range associated.Nodes {
		if !pr.Merged || pr.Number <= 0 || pr.BaseRefName != branch ||
			!strings.EqualFold(pr.Repository.NameWithOwner, repo) {
			continue
		}
		// GitHub identifies earlier rewritten rebase commits by association,
		// whereas mergeCommit points to the resulting tip.
		if eligible != 0 && eligible != pr.Number {
			eligible = -1
		} else {
			eligible = pr.Number
		}
		if pr.MergeCommit != nil && pr.MergeCommit.OID == sha {
			if exact != 0 && exact != pr.Number {
				exact = -1
			} else {
				exact = pr.Number
			}
		}
	}
	if exact != 0 {
		return max(0, exact)
	}
	return max(0, eligible)
}

// CoverageGap reports an incomplete source alongside usable results.
type CoverageGap struct{ Reason string }

func (e *CoverageGap) Error() string { return e.Reason }
