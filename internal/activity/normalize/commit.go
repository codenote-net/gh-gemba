package normalize

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/codenote-net/gh-gemba/internal/activity"
)

// CommitData is the common payload from commit listings and pull requests.
type CommitData struct {
	SHA           string    `json:"sha"`
	Message       string    `json:"message"`
	AuthoredAt    time.Time `json:"authored_at"`
	CommittedAt   time.Time `json:"committed_at"`
	Additions     int       `json:"additions"`
	Deletions     int       `json:"deletions"`
	PRNumber      int       `json:"pr_number,omitempty"`
	MergePRNumber int       `json:"merge_pr_number,omitempty"`
}

func Commit(repo, actor, url string, data CommitData, sources []string) (activity.Activity, error) {
	repo = strings.ToLower(repo)
	org, _, _ := strings.Cut(repo, "/")
	data.AuthoredAt, data.CommittedAt = data.AuthoredAt.UTC(), data.CommittedAt.UTC()
	payload, err := json.Marshal(data)
	if err != nil {
		return activity.Activity{}, err
	}
	return activity.Activity{
		SchemaVersion: 1, ID: "commit:" + repo + "@" + data.SHA, Type: "commit", OccurredAt: data.CommittedAt,
		Actor: actor, Host: "github.com", Org: org, Repo: repo, URL: url, Data: payload, Sources: sources,
	}, nil
}
