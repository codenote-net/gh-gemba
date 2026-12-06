package collect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/codenote-net/gh-gemba/internal/activity"
	"github.com/codenote-net/gh-gemba/internal/activity/normalize"
)

type details struct {
	Reviews       *connection[normalize.Interaction]
	Comments      *connection[normalize.Interaction]
	ReviewThreads *connection[struct{ ID string }]
}

const reviewFields = "id state body url submittedAt author { login }"
const commentFields = "id body url createdAt author { login }"

func (c *Collector) candidateSearch(ctx context.Context, task activity.SearchTask, qualifier string, bounded bool) ([]normalize.SearchNode, error) {
	key := qualifier + ":" + task.Scope()
	if saved, ok := c.candidates[key]; ok {
		return saved, nil
	}
	// State has different enum types on Issue and PullRequest. Alias each one
	// separately, then recover the parent state from the matching fragment.
	document := `query($query:String!, $first:Int!, $after:String) {
		search(query:$query,type:ISSUE,first:$first,after:$after) {
			issueCount pageInfo { hasNextPage endCursor }
			nodes { __typename
				... on Issue { ` + strings.Replace(commonFields, "title state", "title issueState: state", 1) + ` }
				... on PullRequest { ` + strings.Replace(commonFields, "title state", "title prState: state", 1) + ` }
			}
		}
		rateLimit { cost remaining resetAt }
	}`
	lo := task.From.Truncate(time.Second)
	hi := c.now.Truncate(time.Second)
	if bounded {
		hi = lastSecond(task.To)
	}
	if hi.Before(lo) {
		hi = lo
	}
	nodes, err := c.searchRange(ctx, document, qualifier+" "+task.Scope(), "updated", lo, hi, !bounded)
	if err != nil {
		return nil, err
	}
	result := make([]normalize.SearchNode, 0, len(nodes))
	for _, node := range nodes {
		if node.ID == "" || (node.Typename != "Issue" && node.Typename != "PullRequest") {
			return nil, errors.New("GitHub search returned an incomplete interaction candidate")
		}
		if !task.IncludesRepo(node.Repository.NameWithOwner) {
			continue
		}
		if node.PRState != "" {
			node.State = node.PRState
		} else if node.IssueState != "" {
			node.State = node.IssueState
		}
		result = append(result, node)
	}
	c.candidates[key] = result
	return result, nil
}

func (c *Collector) interactions(ctx context.Context, task activity.SearchTask) ([]activity.Activity, error) {
	matches, err := c.candidateSearch(ctx, task, "type:pr reviewed-by:"+task.User, false)
	if err != nil {
		return nil, err
	}
	unique := make(map[string]normalize.SearchNode)
	for _, node := range matches {
		unique[node.ID] = node
	}
	if task.Type == "comment" {
		comments, err := c.candidateSearch(ctx, task, "commenter:"+task.User, false)
		if err != nil {
			return nil, err
		}
		for _, node := range comments {
			unique[node.ID] = node
		}
	}
	for id, node := range c.parents {
		if task.IncludesRepo(node.Repository.NameWithOwner) &&
			(node.Reviews.TotalCount > 0 || (task.Type == "comment" && node.Comments.TotalCount > 0)) {
			unique[id] = node
		}
	}
	ids := make([]string, 0, len(unique))
	for id := range unique {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var pending []normalize.SearchNode
	for _, id := range ids {
		node := unique[id]
		if _, cached := c.details[id]; !cached && (task.Type != "review" || node.Typename == "PullRequest") {
			pending = append(pending, node)
		}
	}
	for batch := range slices.Chunk(pending, 10) {
		if err := c.fetchDetails(ctx, batch); err != nil {
			return nil, err
		}
	}
	var events []activity.Activity
	for _, id := range ids {
		node := unique[id]
		found, err := c.itemInteractions(ctx, task, node)
		if err != nil {
			return nil, err
		}
		events = append(events, found...)
	}
	return events, nil
}

func (c *Collector) itemInteractions(ctx context.Context, task activity.SearchTask, parent normalize.SearchNode) ([]activity.Activity, error) {
	if task.Type == "review" && parent.Typename != "PullRequest" {
		return nil, nil
	}
	item := c.details[parent.ID]
	var events []activity.Activity
	list := item.Comments
	at := func(event normalize.Interaction) time.Time { return event.CreatedAt }
	convert := normalize.Comment
	if task.Type == "review" {
		list = item.Reviews
		at = func(event normalize.Interaction) time.Time { return event.SubmittedAt }
		convert = normalize.Review
	}
	for _, event := range list.Nodes {
		if !strings.EqualFold(event.Author.Login, task.User) || !inPeriod(at(event), task) {
			continue
		}
		normalized, err := convert(parent, event)
		if err != nil {
			return nil, err
		}
		events = append(events, normalized)
	}
	if task.Type == "comment" && item.ReviewThreads != nil && len(item.ReviewThreads.Nodes) > 0 {
		inline, err := c.loadInline(ctx, parent, task.From)
		if err != nil {
			return nil, err
		}
		for _, event := range inline {
			if !strings.EqualFold(event.User.Login, task.User) || !inPeriod(event.CreatedAt, task) {
				continue
			}
			normalized, err := normalize.InlineComment(parent, event)
			if err != nil {
				return nil, err
			}
			events = append(events, normalized)
		}
	}
	return events, nil
}

func (c *Collector) fetchDetails(ctx context.Context, parents []normalize.SearchNode) error {
	var pull, issue string
	reviews, comments := selected(c.types, "review"), selected(c.types, "comment")
	if reviews {
		pull = "reviews(first:25) { nodes { " + reviewFields + " } pageInfo { hasNextPage endCursor } } "
	}
	if comments {
		issue = "comments(first:25) { nodes { " + commentFields + " } pageInfo { hasNextPage endCursor } } "
		pull += issue + "reviewThreads(first:1) { nodes { id } }"
	}
	fragments := "... on PullRequest { " + pull + " }"
	if issue != "" {
		fragments += " ... on Issue { " + issue + " }"
	}
	query := `query($ids:[ID!]!) { nodes(ids:$ids) { id ` + fragments + ` } rateLimit { cost remaining resetAt } }`
	ids := make([]string, 0, len(parents))
	for _, parent := range parents {
		ids = append(ids, parent.ID)
	}
	var reply struct {
		Nodes []*struct {
			ID string
			details
		}
	}
	if err := c.client.GraphQL(ctx, query, map[string]any{"ids": ids}, &reply); err != nil {
		return err
	}
	if len(reply.Nodes) != len(parents) {
		return errors.New("GitHub returned incomplete review or comment details")
	}
	for i, parent := range parents {
		node := reply.Nodes[i]
		pullRequest := parent.Typename == "PullRequest"
		if node == nil || node.ID != parent.ID || (reviews && pullRequest && node.Reviews == nil) ||
			(comments && (node.Comments == nil || (pullRequest && node.ReviewThreads == nil))) {
			return errors.New("GitHub returned incomplete review or comment details")
		}
		if node.Reviews != nil {
			if err := more(ctx, c, parent, "reviews", reviewFields, node.Reviews); err != nil {
				return err
			}
		}
		if node.Comments != nil {
			if err := more(ctx, c, parent, "comments", commentFields, node.Comments); err != nil {
				return err
			}
		}
		c.details[parent.ID] = node.details
	}
	return nil
}

func (c *Collector) loadInline(ctx context.Context, parent normalize.SearchNode, from time.Time) ([]normalize.ReviewComment, error) {
	if cached, ok := c.inline[parent.ID]; ok {
		return cached, nil
	}
	path := fmt.Sprintf("/repos/%s/pulls/%d/comments?", parent.Repository.NameWithOwner, parent.Number) +
		url.Values{"per_page": {"100"}, "since": {from.Truncate(time.Second).Add(-time.Second).Format(time.RFC3339)}}.Encode()
	var comments []normalize.ReviewComment
	err := c.client.PaginateREST(ctx, path, func(page json.RawMessage, _ http.Header) error {
		var items []normalize.ReviewComment
		if err := json.Unmarshal(page, &items); err != nil {
			return errors.New("invalid GitHub inline review comments response")
		}
		comments = append(comments, items...)
		return nil
	})
	if err == nil {
		c.inline[parent.ID] = comments
	}
	return comments, err
}
