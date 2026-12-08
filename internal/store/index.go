package store

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/codenote-net/gh-gemba/internal/activity"
)

var indexFields = map[string][]string{
	"pr_opened": {
		"state", "is_draft", "merged_at", "closed_at", "additions", "deletions", "changed_files",
		"commits_count", "reviews_count", "comments_count", "labels",
	},
	"issue_opened":       {"state", "closed_at", "comments_count", "labels"},
	"pr_review":          {"state"},
	"pr_review_comment":  {"path"},
	"issue_comment":      {},
	"audit":              {"action"},
	"discussion_opened":  {"category", "has_answer", "comments_count"},
	"discussion_comment": {"is_reply", "is_answer"},
	"commit": {"sha", "additions", "deletions", "pr_number", "merge_pr_number",
		"merge_pr_commits_in_output", "on_default_branch"},
}

func activityIndex(entries []activity.Activity) ([]map[string]any, error) {
	index := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		var data map[string]json.RawMessage
		if len(entry.Data) > 0 {
			if err := json.Unmarshal(entry.Data, &data); err != nil {
				return nil, fmt.Errorf("decode activity data for index: %w", err)
			}
		}
		record := map[string]any{
			"id": entry.ID, "type": entry.Type, "occurred_at": entry.OccurredAt,
			"repo": entry.Repo, "url": entry.URL,
		}
		if entry.Subject != nil {
			record["subject"] = entry.Subject
		}
		fields, supported := indexFields[entry.Type]
		for _, field := range fields {
			if value, ok := data[field]; ok {
				record[field] = value
			}
		}
		if supported && entry.Type != "audit" {
			key := "body"
			if entry.Type == "commit" {
				key = "message"
			}
			var text string
			if raw := data[key]; len(raw) > 0 {
				if err := json.Unmarshal(raw, &text); err != nil {
					return nil, fmt.Errorf("decode activity text for index: %w", err)
				}
			}
			if entry.Type == "commit" {
				first, _, _ := strings.Cut(text, "\n")
				record["message_subject"] = strings.TrimSuffix(first, "\r")
			} else {
				record["body_chars"] = utf8.RuneCountInString(text)
			}
		}
		index = append(index, record)
	}
	return index, nil
}

type commitLink struct {
	Contained int `json:"pr_number"`
	Merged    int `json:"merge_pr_number"`
}

func commitPriority(entry activity.Activity) int {
	var link commitLink
	if entry.Type != "commit" || json.Unmarshal(entry.Data, &link) != nil {
		return 0
	}
	if link.Contained > 0 {
		return 2
	}
	if link.Merged > 0 {
		return 1
	}
	return 0
}

func annotateCommitLinks(entries []activity.Activity) error {
	type pullRequest struct {
		repo   string
		number int
	}
	contained := make(map[pullRequest]bool)
	links := make(map[int]commitLink)
	for i, entry := range entries {
		if entry.Type != "commit" || len(entry.Data) == 0 {
			continue
		}
		var link commitLink
		if err := json.Unmarshal(entry.Data, &link); err != nil {
			return fmt.Errorf("decode commit linkage: %w", err)
		}
		links[i] = link
		if link.Contained > 0 {
			contained[pullRequest{strings.ToLower(entry.Repo), link.Contained}] = true
		}
	}
	for i, link := range links {
		entry := &entries[i]
		defaultBranch := slices.Contains(entry.Sources, "rest.repository.commits")
		if link.Merged == 0 && !defaultBranch {
			continue
		}
		var data map[string]json.RawMessage
		if err := json.Unmarshal(entry.Data, &data); err != nil {
			return err
		}
		if data == nil {
			continue
		}
		if link.Merged > 0 {
			if contained[pullRequest{strings.ToLower(entry.Repo), link.Merged}] {
				data["merge_pr_commits_in_output"] = json.RawMessage("true")
			} else {
				data["merge_pr_commits_in_output"] = json.RawMessage("false")
			}
		}
		if defaultBranch {
			data["on_default_branch"] = json.RawMessage("true")
		}
		payload, err := json.Marshal(data)
		if err != nil {
			return err
		}
		entry.Data = payload
	}
	return nil
}
