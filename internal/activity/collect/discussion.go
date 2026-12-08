package collect

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/codenote-net/gh-gemba/internal/activity"
	"github.com/codenote-net/gh-gemba/internal/activity/normalize"
)

const discussionQuery = `query($query:String!, $first:Int!, $after:String) {
	search(query:$query, type:DISCUSSION, first:$first, after:$after) {
		issueCount: discussionCount
		pageInfo { hasNextPage endCursor }
		nodes { ... on Discussion {
			id number title url createdAt closed author { login } repository { nameWithOwner }
			%s
		} }
	}
	rateLimit { cost remaining resetAt }
}`

const discussionCommentFields = `id body url createdAt isAnswer author { login }`

type discussionThread struct {
	normalize.DiscussionComment
	Replies connection[normalize.DiscussionComment]
}

func (c *Collector) discussions(ctx context.Context, task activity.SearchTask) ([]activity.Activity, error) {
	lo := task.From.Truncate(time.Second)
	authoredQuery := fmt.Sprintf(discussionQuery, "body category { name } answer { id } comments(first:1) { totalCount }")
	authored, err := searchRange[normalize.Discussion](ctx, c.client, authoredQuery,
		"author:"+task.User+" "+task.Scope(), "created", lo, lastSecond(task.To), false)
	if err != nil {
		return nil, err
	}
	var events []activity.Activity
	for _, node := range authored {
		if !inPeriod(node.CreatedAt, task) || !strings.EqualFold(node.Author.Login, task.User) ||
			!task.IncludesRepo(node.Repository.NameWithOwner) {
			continue
		}
		event, err := normalize.OpenedDiscussion(node)
		if err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	hi := c.now.Truncate(time.Second)
	if hi.Before(lo) {
		hi = lo
	}
	candidates, err := searchRange[normalize.Discussion](ctx, c.client, fmt.Sprintf(discussionQuery, ""),
		"commenter:"+task.User+" "+task.Scope(), "updated", lo, hi, true)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	for _, node := range candidates {
		if !task.IncludesRepo(node.Repository.NameWithOwner) || seen[node.ID] {
			continue
		}
		seen[node.ID] = true
		comments, ok := c.discussionComments[node.ID]
		if !ok {
			comments, err = c.discussionReplies(ctx, task, node)
			if err != nil {
				return nil, err
			}
			c.discussionComments[node.ID] = comments
		}
		events = append(events, comments...)
	}
	return events, nil
}

func (c *Collector) discussionReplies(ctx context.Context, task activity.SearchTask, parent normalize.Discussion) ([]activity.Activity, error) {
	if parent.ID == "" {
		return nil, errors.New("GitHub discussion lacks a node ID")
	}
	fields := discussionCommentFields + ` replies(first:25) { nodes { ` + discussionCommentFields +
		` } pageInfo { hasNextPage endCursor } }`
	var threads []discussionThread
	err := nodePages(ctx, c.client, parent.ID, "Discussion", "comments", fields, "",
		func(thread discussionThread) { threads = append(threads, thread) })
	if err != nil {
		return nil, err
	}
	var events []activity.Activity
	add := func(node normalize.DiscussionComment, reply bool) error {
		if !strings.EqualFold(node.Author.Login, task.User) || !inPeriod(node.CreatedAt, task) {
			return nil
		}
		event, err := normalize.CommentOnDiscussion(parent, node, reply)
		if err == nil {
			events = append(events, event)
		}
		return err
	}
	for _, thread := range threads {
		if err := add(thread.DiscussionComment, false); err != nil {
			return nil, err
		}
		replies := thread.Replies
		if replies.PageInfo.HasNextPage {
			if replies.PageInfo.EndCursor == "" {
				return nil, errors.New("GitHub discussion replies lack a continuation cursor")
			}
			err := nodePages(ctx, c.client, thread.ID, "DiscussionComment", "replies", discussionCommentFields,
				replies.PageInfo.EndCursor, func(node normalize.DiscussionComment) { replies.Nodes = append(replies.Nodes, node) })
			if err != nil {
				return nil, err
			}
		}
		for _, reply := range replies.Nodes {
			if err := add(reply, true); err != nil {
				return nil, err
			}
		}
	}
	return events, nil
}
