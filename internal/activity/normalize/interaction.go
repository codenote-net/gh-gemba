package normalize

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/codenote-net/gh-gemba/internal/activity"
)

// Interaction holds the fields needed to normalize a review or comment.
type Interaction struct {
	ID, Body, URL, State string
	Author               struct{ Login string }
	CreatedAt            time.Time
	SubmittedAt          time.Time
}

// ReviewComment is the REST projection of an inline review comment.
type ReviewComment struct {
	ID        string    `json:"node_id"`
	URL       string    `json:"html_url"`
	CreatedAt time.Time `json:"created_at"`
	ReviewID  *int      `json:"pull_request_review_id"`
	Line      *int      `json:"line"`
	Path      string
	Body      string
	User      struct{ Login string }
}

func Review(parent SearchNode, node Interaction) (activity.Activity, error) {
	payload := struct {
		State       string    `json:"state"`
		Body        string    `json:"body"`
		SubmittedAt time.Time `json:"submitted_at"`
	}{node.State, node.Body, node.SubmittedAt.UTC()}
	return interaction(parent, "pr_review", node.ID, node.URL, node.Author.Login, node.SubmittedAt, "graphql.pull_request.reviews", payload)
}

func Comment(parent SearchNode, node Interaction) (activity.Activity, error) {
	return interaction(parent, "issue_comment", node.ID, node.URL, node.Author.Login, node.CreatedAt,
		"graphql.issue_or_pull_request.comments", struct {
			Body string `json:"body"`
		}{node.Body})
}

func InlineComment(parent SearchNode, node ReviewComment) (activity.Activity, error) {
	payload := struct {
		Body     string `json:"body"`
		Path     string `json:"path"`
		Line     *int   `json:"line"`
		ReviewID *int   `json:"review_id"`
	}{node.Body, node.Path, node.Line, node.ReviewID}
	return interaction(parent, "pr_review_comment", node.ID, node.URL, node.User.Login, node.CreatedAt, "rest.pull_request.review_comments", payload)
}

func interaction(parent SearchNode, kind, id, url, actor string, at time.Time, source string, payload any) (activity.Activity, error) {
	if id == "" {
		return activity.Activity{}, errors.New("GitHub interaction lacks a node ID")
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return activity.Activity{}, err
	}
	repo := parent.Repository.NameWithOwner
	org, _, _ := strings.Cut(repo, "/")
	subjectKind := "issue"
	switch parent.Typename {
	case "PullRequest":
		subjectKind = "pull_request"
	case "Discussion":
		subjectKind = "discussion"
	}
	return activity.Activity{
		SchemaVersion: 1, ID: kind + ":" + id, Type: kind, OccurredAt: at.UTC(), Actor: actor, Host: "github.com",
		Org: org, Repo: repo, URL: url, Data: data, Sources: []string{source},
		Subject: &activity.Subject{Kind: subjectKind, Number: parent.Number, Title: parent.Title, Author: parent.Author.Login, State: parent.State},
	}, nil
}
