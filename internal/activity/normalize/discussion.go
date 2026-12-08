package normalize

import (
	"time"

	"github.com/codenote-net/gh-gemba/internal/activity"
)

type Discussion struct {
	ID, Body, URL, Title string
	Number               int
	CreatedAt            time.Time
	Closed               bool
	Author               struct{ Login string }
	Repository           struct{ NameWithOwner string }
	Category             struct{ Name string }
	Answer               *struct{ ID string }
	Comments             struct{ TotalCount int }
}

type DiscussionComment struct {
	ID, Body, URL string
	Author        struct{ Login string }
	CreatedAt     time.Time
	IsAnswer      bool
}

func OpenedDiscussion(node Discussion) (activity.Activity, error) {
	return interaction(discussionSubject(node), "discussion_opened", node.ID, node.URL, node.Author.Login, node.CreatedAt,
		"graphql.search.discussion", struct {
			Title         string `json:"title"`
			Body          string `json:"body"`
			Category      string `json:"category"`
			HasAnswer     bool   `json:"has_answer"`
			CommentsCount int    `json:"comments_count"`
		}{node.Title, node.Body, node.Category.Name, node.Answer != nil, node.Comments.TotalCount})
}

func CommentOnDiscussion(parent Discussion, node DiscussionComment, reply bool) (activity.Activity, error) {
	return interaction(discussionSubject(parent), "discussion_comment", node.ID, node.URL, node.Author.Login, node.CreatedAt,
		"graphql.discussion.comments", struct {
			Body     string `json:"body"`
			IsReply  bool   `json:"is_reply"`
			IsAnswer bool   `json:"is_answer"`
		}{node.Body, reply, node.IsAnswer})
}

func discussionSubject(node Discussion) SearchNode {
	parent := SearchNode{ID: node.ID, Typename: "Discussion", Number: node.Number, Title: node.Title, State: "OPEN"}
	if node.Closed {
		parent.State = "CLOSED"
	}
	parent.Author.Login = node.Author.Login
	parent.Repository.NameWithOwner = node.Repository.NameWithOwner
	return parent
}
