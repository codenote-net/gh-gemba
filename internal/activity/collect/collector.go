package collect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/codenote-net/gh-gemba/internal/activity"
	"github.com/codenote-net/gh-gemba/internal/activity/normalize"
	"github.com/codenote-net/gh-gemba/internal/ghclient"
)

// Collector shares fetched details across overlapping tasks in one run.
type Collector struct {
	client             *ghclient.Client
	now                time.Time
	types              []string
	opened             map[string]activity.Activity
	parents            map[string]normalize.SearchNode
	candidates         map[string][]normalize.SearchNode
	details            map[string]details
	inline             map[string][]normalize.ReviewComment
	discussionComments map[string][]activity.Activity
	repositories       map[string]struct{}
	repositoryNames    map[string]string // GitHub spelling keyed by lowercase repository name.
	defaultBranch      map[string][]commitRecord
	prCommits          map[string][]commitRecord
}

func New(client *ghclient.Client, types []string, now time.Time) *Collector {
	return &Collector{
		client: client, now: now.UTC(), types: types,
		opened: make(map[string]activity.Activity), parents: make(map[string]normalize.SearchNode),
		candidates: make(map[string][]normalize.SearchNode), details: make(map[string]details),
		inline: make(map[string][]normalize.ReviewComment), repositories: make(map[string]struct{}),
		repositoryNames:    make(map[string]string),
		discussionComments: make(map[string][]activity.Activity),
		defaultBranch:      make(map[string][]commitRecord), prCommits: make(map[string][]commitRecord),
	}
}

func (c *Collector) rememberRepository(name string) string {
	key := strings.ToLower(name)
	if c.repositoryNames[key] == "" {
		c.repositoryNames[key] = name
	}
	return key
}

// RememberOpened restores shared discovery data from completed opening tasks.
func (c *Collector) RememberOpened(events []activity.Activity) {
	for _, event := range events {
		if event.Type == "pr_opened" {
			c.repositories[c.rememberRepository(event.Repo)] = struct{}{}
		}
		if event.Subject == nil || (event.Type != "pr_opened" && event.Type != "issue_opened") {
			continue
		}
		_, id, ok := strings.Cut(event.ID, ":")
		if !ok || id == "" {
			continue
		}
		if _, exists := c.parents[id]; exists {
			continue
		}
		var counts struct {
			Comments int `json:"comments_count"`
			Reviews  int `json:"reviews_count"`
		}
		if json.Unmarshal(event.Data, &counts) != nil {
			continue
		}
		node := normalize.SearchNode{ID: id, Typename: "Issue", Number: event.Subject.Number,
			Title: event.Subject.Title, State: event.Subject.State}
		if event.Type == "pr_opened" {
			node.Typename = "PullRequest"
		}
		node.Author.Login, node.Repository.NameWithOwner = event.Subject.Author, event.Repo
		node.Comments.TotalCount, node.Reviews.TotalCount = counts.Comments, counts.Reviews
		c.parents[id] = node
	}
}

func (c *Collector) Run(ctx context.Context, task activity.SearchTask) ([]activity.Activity, error) {
	switch task.Type {
	case "pr", "issue":
		events, err := c.authored(ctx, task)
		if err == nil {
			c.RememberOpened(events)
		}
		return events, err
	case "review", "comment":
		return c.interactions(ctx, task)
	case "discussion":
		return c.discussions(ctx, task)
	case "audit":
		return c.audit(ctx, task)
	case "commit":
		return c.commits(ctx, task)
	default:
		return nil, errors.New("unsupported collection task")
	}
}

type connection[T any] struct {
	Nodes    []T
	PageInfo ghclient.PageInfo
}

func nodePages[T any](ctx context.Context, client *ghclient.Client, id, typename, field, fields, after string, visit func(T)) error {
	query := fmt.Sprintf(`query($id:ID!, $first:Int!, $after:String) {
		node(id:$id) { ... on %s { items: %s(first:$first,after:$after) {
			nodes { %s } pageInfo { hasNextPage endCursor }
		} } }
		rateLimit { cost remaining resetAt }
	}`, typename, field, fields)
	return client.PaginateGraphQL(ctx, query, map[string]any{"id": id, "after": cursor(after)}, 100,
		func(data json.RawMessage) (ghclient.PageInfo, error) {
			var reply struct {
				Node struct{ Items *connection[T] }
			}
			if err := json.Unmarshal(data, &reply); err != nil || reply.Node.Items == nil {
				return ghclient.PageInfo{}, errors.New("invalid GitHub item connection")
			}
			for _, node := range reply.Node.Items.Nodes {
				visit(node)
			}
			return reply.Node.Items.PageInfo, nil
		})
}

func cursor(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func more[T any](ctx context.Context, c *Collector, node normalize.SearchNode, field, fields string, page *connection[T]) error {
	if !page.PageInfo.HasNextPage {
		return nil
	}
	if page.PageInfo.EndCursor == "" {
		return errors.New("GitHub item connection lacks a continuation cursor")
	}
	return nodePages(ctx, c.client, node.ID, node.Typename, field, fields, page.PageInfo.EndCursor, func(item T) {
		page.Nodes = append(page.Nodes, item)
	})
}

func selected(types []string, kind string) bool { return slices.Contains(types, kind) }
