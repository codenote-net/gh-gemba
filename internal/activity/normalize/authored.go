// Package normalize maps GitHub responses to activity records.
package normalize

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/codenote-net/gh-gemba/internal/activity"
)

// SearchNode is the authored issue or pull request projection from GraphQL.
type SearchNode struct {
	PRState    string
	IssueState string
	UpdatedAt  time.Time
	IsDraft    bool
	Commits    struct{ TotalCount int }
	Reviews    struct{ TotalCount int }
	Comments   struct{ TotalCount int }
	Files      struct {
		Nodes    []ChangedFile
		PageInfo struct {
			HasNextPage bool
			EndCursor   string
		}
	}
	FilesTruncated bool
	Typename       string `json:"__typename"`
	ID             string
	Number         int
	Title          string
	Body           string
	State          string
	URL            string
	CreatedAt      time.Time
	Author         struct{ Login string }
	Repository     struct{ NameWithOwner string }
	Labels         Labels
	MergedAt       *time.Time
	ClosedAt       *time.Time
	Additions      int
	Deletions      int
	ChangedFiles   int
	BaseRefName    string
	HeadRefName    string
}

// Labels holds one page of label names.
type Labels struct {
	Nodes    []struct{ Name string }
	PageInfo struct {
		HasNextPage bool
		EndCursor   string
	}
}

// Authored converts a search node to a PR or issue creation activity.
// ChangedFile is the metadata projection of a pull request file.
type ChangedFile struct {
	Path       string `json:"path"`
	Additions  int    `json:"additions"`
	Deletions  int    `json:"deletions"`
	ChangeType string `json:"change_type"`
}

func (f *ChangedFile) UnmarshalJSON(data []byte) error {
	type file ChangedFile
	wire := struct {
		*file
		GraphQLChangeType string `json:"changeType"`
	}{file: (*file)(f)}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	if wire.GraphQLChangeType != "" {
		f.ChangeType = wire.GraphQLChangeType
	}
	return nil
}

func Authored(node SearchNode) (activity.Activity, error) {
	org, repo, ok := strings.Cut(node.Repository.NameWithOwner, "/")
	if !ok || org == "" || repo == "" || node.ID == "" || node.CreatedAt.IsZero() || node.Author.Login == "" {
		return activity.Activity{}, errors.New("authored item lacks required identity fields")
	}
	labels := make([]string, 0, len(node.Labels.Nodes))
	for _, label := range node.Labels.Nodes {
		labels = append(labels, label.Name)
	}
	slices.Sort(labels)
	common := authoredData{Title: node.Title, Body: node.Body, State: node.State, Labels: slices.Compact(labels), CommentsCount: node.Comments.TotalCount}

	var kind, subject string
	var payload any
	switch node.Typename {
	case "PullRequest":
		kind, subject = "pr_opened", "pull_request"
		files := append([]ChangedFile{}, node.Files.Nodes...)
		slices.SortFunc(files, func(a, b ChangedFile) int { return strings.Compare(a.Path, b.Path) })
		payload = struct {
			authoredData
			ClosedAt       *time.Time    `json:"closed_at"`
			IsDraft        bool          `json:"is_draft"`
			CommitsCount   int           `json:"commits_count"`
			ReviewsCount   int           `json:"reviews_count"`
			Files          []ChangedFile `json:"files"`
			FilesTruncated bool          `json:"files_truncated,omitempty"`
			MergedAt       *time.Time    `json:"merged_at"`
			Additions      int           `json:"additions"`
			Deletions      int           `json:"deletions"`
			ChangedFiles   int           `json:"changed_files"`
			Base           string        `json:"base"`
			Head           string        `json:"head"`
		}{common, utc(node.ClosedAt), node.IsDraft, node.Commits.TotalCount, node.Reviews.TotalCount, files, node.FilesTruncated || len(files) < node.ChangedFiles, utc(node.MergedAt), node.Additions, node.Deletions, node.ChangedFiles, node.BaseRefName, node.HeadRefName}
	case "Issue":
		kind, subject = "issue_opened", "issue"
		payload = struct {
			authoredData
			ClosedAt *time.Time `json:"closed_at"`
		}{common, utc(node.ClosedAt)}
	default:
		return activity.Activity{}, errors.New("unsupported authored search result")
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return activity.Activity{}, err
	}
	return activity.Activity{
		SchemaVersion: 1, ID: kind + ":" + node.ID, Type: kind, OccurredAt: node.CreatedAt.UTC(),
		Actor: node.Author.Login, Host: "github.com", Org: org, Repo: node.Repository.NameWithOwner, URL: node.URL,
		Subject: &activity.Subject{Kind: subject, Number: node.Number, Title: node.Title, Author: node.Author.Login, State: node.State},
		Data:    data, Sources: []string{"graphql.search.author"},
	}, nil
}

type authoredData struct {
	Title         string   `json:"title"`
	Body          string   `json:"body"`
	State         string   `json:"state"`
	Labels        []string `json:"labels"`
	CommentsCount int      `json:"comments_count"`
}

func utc(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	normalized := value.UTC()
	return &normalized
}
