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
        id number title body state url createdAt
        author { login }
        repository { nameWithOwner }
        labels(first: 100) { nodes { name } pageInfo { hasNextPage endCursor } }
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

// Authored retrieves and normalizes a planned search task.
func Authored(ctx context.Context, client *ghclient.Client, task activity.SearchTask) ([]activity.Activity, error) {
	// GitHub's inclusive bounds have second precision. Round the lower bound
	// down and find the last second that intersects the half-open interval.
	lo := task.From.UTC().Truncate(time.Second)
	hi := task.To.UTC().Add(-time.Nanosecond).Truncate(time.Second)
	items, err := searchWindow(ctx, client, task, lo, hi)
	if err != nil {
		return nil, err
	}
	result := make([]activity.Activity, 0, len(items))
	for _, node := range items {
		expected := (task.Type == "pr" && node.Typename == "PullRequest") ||
			(task.Type == "issue" && node.Typename == "Issue")
		if !expected {
			return nil, errors.New("GitHub search returned an unexpected item type")
		}
		if node.CreatedAt.IsZero() {
			return nil, errors.New("GitHub search returned an item without a creation timestamp")
		}
		if node.CreatedAt.Before(task.From) || !node.CreatedAt.Before(task.To) ||
			!strings.EqualFold(node.Author.Login, task.User) || !strings.EqualFold(node.Repository.NameWithOwner, task.Repo) {
			continue
		}
		if err := addLabels(ctx, client, &node); err != nil {
			return nil, err
		}
		event, err := normalize.Authored(node)
		if err != nil {
			return nil, err
		}
		result = append(result, event)
	}
	return result, nil
}

func searchWindow(ctx context.Context, client *ghclient.Client, task activity.SearchTask, lo, hi time.Time) ([]normalize.SearchNode, error) {
	query := fmt.Sprintf("type:%s author:%s repo:%s created:%s..%s", task.Type, task.User, task.Repo,
		lo.Format(time.RFC3339), hi.Format(time.RFC3339))
	var matches []normalize.SearchNode
	document := fmt.Sprintf(searchQuery, "Issue", "closedAt")
	if task.Type == "pr" {
		document = fmt.Sprintf(searchQuery, "PullRequest", "mergedAt additions deletions changedFiles baseRefName headRefName")
	}
	err := client.PaginateGraphQL(ctx, document, map[string]any{"query": query}, 25,
		func(data json.RawMessage) (ghclient.PageInfo, error) {
			var response struct {
				Search *struct {
					IssueCount *int
					PageInfo   ghclient.PageInfo
					Nodes      []normalize.SearchNode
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
	// Compute the midpoint in whole seconds without overflowing a time.Duration.
	mid := time.Unix(lo.Unix()+(hi.Unix()-lo.Unix())/2, 0).UTC()
	left, err := searchWindow(ctx, client, task, lo, mid)
	if err != nil {
		return nil, err
	}
	right, err := searchWindow(ctx, client, task, mid.Add(time.Second), hi)
	if err != nil {
		return nil, err
	}
	return append(left, right...), nil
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
