// Package collect retrieves activity events from GitHub.
package collect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/codenote-net/gh-gemba/internal/activity"
	"github.com/codenote-net/gh-gemba/internal/activity/normalize"
	"github.com/codenote-net/gh-gemba/internal/ghclient"
)

const searchQuery = `query($query: String!, $first: Int!, $after: String) {
  search(query: $query, type: ISSUE, first: $first, after: $after) {
    issueCount
    pageInfo { hasNextPage endCursor }
    nodes {
      __typename
      ... on %s {
        %s
      }
    }
  }
  rateLimit { cost remaining resetAt }
}`

const labelQuery = `query($id: ID!, $first: Int!, $after: String) {
  node(id: $id) {
    ... on Labelable {
      labels(first: $first, after: $after) { nodes { name } pageInfo { hasNextPage endCursor } }
    }
  }
  rateLimit { cost remaining resetAt }
}`

const searchLimit = 1000

var errOverSearchLimit = errors.New("GitHub search result limit exceeded")

const commonFields = `id number title state url createdAt updatedAt
  author { login }
  repository { nameWithOwner }`

const filesFields = `path additions deletions changeType`

func (c *Collector) authored(ctx context.Context, task activity.SearchTask) ([]activity.Activity, error) {
	typename, extra := "Issue", "closedAt"
	if task.Type == "pr" {
		typename = "PullRequest"
		extra = `closedAt mergedAt additions deletions changedFiles baseRefName headRefName isDraft
			commits(first: 1) { totalCount }
			reviews(first: 1) { totalCount }
			files(first: 25) { nodes { ` + filesFields + ` } pageInfo { hasNextPage endCursor } }`
	}
	document := fmt.Sprintf(searchQuery, typename, commonFields+` body comments(first: 1) { totalCount }
		labels(first: 100) { nodes { name } pageInfo { hasNextPage endCursor } } `+extra)
	prefix := fmt.Sprintf("type:%s author:%s %s", task.Type, task.User, task.Scope())
	items, err := c.searchRange(ctx, document, prefix, "created", task.From.Truncate(time.Second), lastSecond(task.To), false)
	if err != nil {
		return nil, err
	}
	result := make([]activity.Activity, 0, len(items))
	for _, node := range items {
		if node.Typename != typename || node.CreatedAt.IsZero() {
			return nil, errors.New("GitHub search returned an incomplete authored item")
		}
		if !inPeriod(node.CreatedAt, task) || !strings.EqualFold(node.Author.Login, task.User) ||
			!task.IncludesRepo(node.Repository.NameWithOwner) {
			continue
		}
		event, ok := c.opened[node.ID]
		if !ok {
			if err := addLabels(ctx, c.client, &node); err != nil {
				return nil, err
			}
			if err := c.addFiles(ctx, &node); err != nil {
				return nil, err
			}
			event, err = normalize.Authored(node)
			if err != nil {
				return nil, err
			}
			c.opened[node.ID] = event
			c.parents[node.ID] = node
		}
		result = append(result, event)
	}
	return result, nil
}

func lastSecond(t time.Time) time.Time {
	return t.UTC().Add(-time.Nanosecond).Truncate(time.Second)
}

func inPeriod(t time.Time, task activity.SearchTask) bool {
	return !t.IsZero() && !t.Before(task.From) && t.Before(task.To)
}

func (c *Collector) searchRange(ctx context.Context, document, prefix, field string, lo, hi time.Time, openEnd bool) ([]normalize.SearchNode, error) {
	return searchRange[normalize.SearchNode](ctx, c.client, document, prefix, field, lo, hi, openEnd)
}

func searchRange[T any](ctx context.Context, client *ghclient.Client, document, prefix, field string, lo, hi time.Time, openEnd bool) ([]T, error) {
	bounds := lo.Format(time.RFC3339) + ".." + hi.Format(time.RFC3339)
	if openEnd {
		bounds = ">=" + lo.Format(time.RFC3339)
	}
	query := prefix + " " + field + ":" + bounds
	var matches []T
	err := client.PaginateGraphQL(ctx, document, map[string]any{"query": query}, 25,
		func(data json.RawMessage) (ghclient.PageInfo, error) {
			var response struct {
				Search *struct {
					IssueCount *int
					PageInfo   ghclient.PageInfo
					Nodes      []T
				}
			}
			if err := json.Unmarshal(data, &response); err != nil || response.Search == nil || response.Search.IssueCount == nil {
				return ghclient.PageInfo{}, errors.New("invalid GitHub search response")
			}
			if *response.Search.IssueCount > searchLimit || len(matches)+len(response.Search.Nodes) > searchLimit ||
				(len(matches)+len(response.Search.Nodes) == searchLimit && response.Search.PageInfo.HasNextPage) {
				return ghclient.PageInfo{}, errOverSearchLimit
			}
			matches = append(matches, response.Search.Nodes...)
			return response.Search.PageInfo, nil
		})
	if !errors.Is(err, errOverSearchLimit) {
		return matches, err
	}
	if !lo.Before(hi) {
		return nil, fmt.Errorf("GitHub search exceeds %d results in one second at %s", searchLimit, lo.Format(time.RFC3339))
	}
	mid := time.Unix(lo.Unix()+(hi.Unix()-lo.Unix())/2, 0).UTC()
	left, err := searchRange[T](ctx, client, document, prefix, field, lo, mid, false)
	if err != nil {
		return nil, err
	}
	right, err := searchRange[T](ctx, client, document, prefix, field, mid.Add(time.Second), hi, openEnd)
	if err != nil {
		return nil, err
	}
	return append(left, right...), nil
}

func (c *Collector) addFiles(ctx context.Context, node *normalize.SearchNode) error {
	if node.Files.PageInfo.HasNextPage {
		if node.Files.PageInfo.EndCursor == "" {
			return errors.New("GitHub file response lacks a continuation cursor")
		}
		err := nodePages(ctx, c.client, node.ID, "PullRequest", "files", filesFields,
			node.Files.PageInfo.EndCursor, func(file normalize.ChangedFile) {
				node.Files.Nodes = append(node.Files.Nodes, file)
			})
		if err != nil {
			return err
		}
	}
	node.FilesTruncated = len(node.Files.Nodes) < node.ChangedFiles
	return nil
}

func addLabels(ctx context.Context, client *ghclient.Client, node *normalize.SearchNode) error {
	if !node.Labels.PageInfo.HasNextPage {
		return nil
	}
	if node.Labels.PageInfo.EndCursor == "" {
		return errors.New("GitHub labels response lacks a continuation cursor")
	}
	return client.PaginateGraphQL(ctx, labelQuery, map[string]any{"id": node.ID, "after": node.Labels.PageInfo.EndCursor}, 100,
		func(data json.RawMessage) (ghclient.PageInfo, error) {
			var response struct {
				Node *struct{ Labels *normalize.Labels }
			}
			if err := json.Unmarshal(data, &response); err != nil || response.Node == nil || response.Node.Labels == nil {
				return ghclient.PageInfo{}, errors.New("invalid GitHub labels response")
			}
			labels := response.Node.Labels
			node.Labels.Nodes = append(node.Labels.Nodes, labels.Nodes...)
			return ghclient.PageInfo{HasNextPage: labels.PageInfo.HasNextPage, EndCursor: labels.PageInfo.EndCursor}, nil
		})
}
