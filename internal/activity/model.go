package activity

import (
	"encoding/json"
	"time"
)

// Activity is one normalized event in activities.jsonl or audit.jsonl.
type Activity struct {
	SchemaVersion int             `json:"schema_version"`
	ID            string          `json:"id"`
	Type          string          `json:"type"`
	OccurredAt    time.Time       `json:"occurred_at"`
	Actor         string          `json:"actor"`
	Host          string          `json:"host"`
	Org           string          `json:"org,omitempty"`
	Repo          string          `json:"repo,omitempty"`
	URL           string          `json:"url"`
	Subject       *Subject        `json:"subject,omitempty"`
	Data          json.RawMessage `json:"data"`
	Sources       []string        `json:"sources"`
}

// Subject describes the GitHub object an activity concerns.
type Subject struct {
	Kind   string `json:"kind"`
	Number int    `json:"number,omitempty"`
	Title  string `json:"title,omitempty"`
	Author string `json:"author,omitempty"`
	State  string `json:"state,omitempty"`
}

// Params identifies the collection to resume or repeat.
type Params struct {
	User                  string    `json:"user"`
	From                  time.Time `json:"from"`
	To                    time.Time `json:"to"`
	Enterprise            string    `json:"enterprise,omitempty"`
	Orgs                  []string  `json:"orgs"`
	Repos                 []string  `json:"repos"`
	Types                 []string  `json:"types"`
	AuditIncludeWorkflows bool      `json:"audit_include_workflows"`
}

// Task records checkpoint status and counts for a unit of collection.
type Task struct {
	ID         string     `json:"id"`
	Status     TaskStatus `json:"status"`
	Requests   int        `json:"requests"`
	Items      int        `json:"items"`
	Reason     string     `json:"reason,omitempty"`
	Hint       string     `json:"hint,omitempty"`
	PartialSSO bool       `json:"partial_sso,omitempty"`
}

// TaskStatus describes a checkpoint's progress.
type TaskStatus string

const (
	Pending TaskStatus = "pending"
	Done    TaskStatus = "done"
	Failed  TaskStatus = "failed"
	Skipped TaskStatus = "skipped"
)

// Manifest describes the run, its results, and known coverage gaps.
type Manifest struct {
	SchemaVersion         int                   `json:"schema_version"`
	ToolVersion           string                `json:"tool_version"`
	Params                Params                `json:"params"`
	StartedAt             time.Time             `json:"started_at"`
	FinishedAt            time.Time             `json:"finished_at"`
	Status                string                `json:"status"`
	ExpandedOrganizations []string              `json:"expanded_organizations"`
	AuditActionCounts     map[string]int        `json:"audit_action_counts"`
	Counts                map[string]int        `json:"counts"`
	Tasks                 []Task                `json:"tasks"`
	Skipped               []SkippedSource       `json:"skipped"`
	Caveats               []string              `json:"caveats"`
	RateLimit             RateLimit             `json:"rate_limit"`
	Files                 map[string]OutputFile `json:"files"`
}

// EnterpriseExpansion records completed discovery for resuming a run.
type EnterpriseExpansion struct {
	Organizations []string `json:"organizations"`
	PartialSSO    bool     `json:"partial_sso,omitempty"`
}

// OutputFile describes a published file. Text documentation has zero records.
type OutputFile struct {
	Records int   `json:"records"`
	Bytes   int64 `json:"bytes"`
}

// SkippedSource describes an unavailable data source and optional remediation.
type SkippedSource struct {
	Source string `json:"source"`
	Reason string `json:"reason"`
	Hint   string `json:"hint,omitempty"`
}

// RateLimit summarizes the run's quota observations.
type RateLimit struct {
	RESTRemaining    *int           `json:"rest_remaining"`
	SearchRemaining  *int           `json:"search_remaining"`
	GraphQLRemaining *int           `json:"graphql_remaining"`
	AuditRemaining   *int           `json:"audit_remaining"`
	RequestsByBucket map[string]int `json:"requests_by_bucket,omitempty"`
	WaitedSeconds    float64        `json:"waited_seconds"`
}
