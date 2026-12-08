// Package store persists checkpoints and assembles normalized activity output.
package store

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/codenote-net/gh-gemba/internal/activity"
)

// Store manages one run. Share a single instance among workers in the same process.
// A run directory supports one writer process at a time.
type Store struct {
	dir   string
	mu    sync.Mutex
	tasks map[string]activity.Task
}

// Open restores checkpoints for a collection. Files are created on the first write.
func Open(out, host string, params activity.Params) (*Store, error) {
	dir, err := runDir(out, host, params)
	if err != nil {
		return nil, err
	}
	s := &Store{dir: dir, tasks: make(map[string]activity.Task)}
	err = readJSONL(s.statePath("tasks.jsonl"), func(task activity.Task) error {
		if err := validateTask(task); err != nil {
			return err
		}
		s.tasks[task.ID] = task
		return nil
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("load checkpoints: %w", err)
	}
	return s, nil
}

// Dir returns the run directory.
func (s *Store) Dir() string { return s.dir }

// Task returns the last checkpoint for an ID, if any.
func (s *Store) Task(id string) (activity.Task, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	task, ok := s.tasks[id]
	return task, ok
}

// SaveTask records a pending, failed, or skipped checkpoint.
func (s *Store) SaveTask(task activity.Task) error {
	if task.Status == activity.Done {
		return errors.New("use CompleteTask to record a done checkpoint")
	}
	if err := validateTask(task); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tasks[task.ID].Status == activity.Done {
		return errors.New("completed task requires a state reset")
	}
	return s.saveTask(task)
}

// CompleteTask publishes the spool before marking the task done.
func (s *Store) CompleteTask(id string, requests int, entries []activity.Activity) error {
	return s.FinishTask(activity.Task{ID: id, Requests: requests}, entries)
}

// FinishTask publishes the spool and preserves any task coverage metadata.
func (s *Store) FinishTask(task activity.Task, entries []activity.Activity) error {
	task.Status, task.Items = activity.Done, len(entries)
	id := task.ID
	if err := validateTask(task); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tasks[id].Status == activity.Done {
		return nil
	}
	if err := writeJSONL(s.spoolPath(id), entries); err != nil {
		return fmt.Errorf("write task spool: %w", err)
	}
	return s.saveTask(task)
}

// ReadSpool reads a completed task's normalized entries.
func (s *Store) ReadSpool(id string) ([]activity.Activity, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tasks[id].Status != activity.Done {
		return nil, errors.New("task has no completed spool")
	}
	var entries []activity.Activity
	err := readJSONL(s.spoolPath(id), func(entry activity.Activity) error {
		entries = append(entries, entry)
		return nil
	})
	return entries, err
}

// Enterprise reads the successful expansion saved with the run checkpoints.
func (s *Store) Enterprise() (*activity.EnterpriseExpansion, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := os.ReadFile(s.statePath("enterprise.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var state *activity.EnterpriseExpansion
	if err := json.Unmarshal(data, &state); err != nil || state == nil || state.Organizations == nil {
		return nil, errors.New("invalid enterprise expansion checkpoint")
	}
	return state, nil
}

// SaveEnterprise persists a successful expansion for network-free resumption.
func (s *Store) SaveEnterprise(state activity.EnterpriseExpansion) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return atomicWrite(s.statePath("enterprise.json"), func(w io.Writer) error {
		return json.NewEncoder(w).Encode(state)
	})
}

// Reset discards the checkpoints and spool for a forced rerun.
func (s *Store) Reset() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	discard, err := os.MkdirTemp(s.dir, ".discard-state-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(discard) }()
	if err := os.Rename(s.statePath(), filepath.Join(discard, "state")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	clear(s.tasks)
	return nil
}

// BuildActivities assembles the completed spool into activities.jsonl.
func (s *Store) BuildActivities() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := s.assembleActivities()
	if err != nil {
		return err
	}
	entries = slices.DeleteFunc(entries, func(entry activity.Activity) bool { return entry.Type == "audit" })
	return writeJSONL(filepath.Join(s.dir, "activities.jsonl"), entries)
}

// ReadManifest reads the last published summary for the current run directory.
func (s *Store) ReadManifest() (activity.Manifest, error) {
	var manifest activity.Manifest
	data, err := os.ReadFile(filepath.Join(s.dir, "manifest.json"))
	if err != nil {
		return manifest, err
	}
	err = json.Unmarshal(data, &manifest)
	return manifest, err
}

// WriteOutputs publishes the activity files, schema, and manifest for a run.
// Counts reflect the deduplicated activities written, including resumed spools.
func (s *Store) WriteOutputs(manifest activity.Manifest, schema string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := s.assembleActivities()
	if err != nil {
		return err
	}
	manifest.Counts = make(map[string]int)
	manifest.AuditActionCounts = make(map[string]int)
	if manifest.ExpandedOrganizations == nil {
		manifest.ExpandedOrganizations = []string{}
	}
	for _, kind := range manifest.Params.Types {
		for _, eventType := range outputTypes[kind] {
			manifest.Counts[eventType] = 0
		}
	}
	activities := entries[:0]
	var audits []activity.Activity
	for _, entry := range entries {
		manifest.Counts[entry.Type]++
		if entry.Type == "audit" {
			var data struct{ Action string }
			if err := json.Unmarshal(entry.Data, &data); err != nil {
				return fmt.Errorf("decode audit action: %w", err)
			}
			manifest.AuditActionCounts[data.Action]++
			audits = append(audits, entry)
			continue
		}
		activities = append(activities, entry)
	}
	index, err := activityIndex(activities)
	if err != nil {
		return err
	}
	manifest.Files = make(map[string]activity.OutputFile)
	if err := publishJSONL(s.dir, "activities.jsonl", activities, manifest.Files); err != nil {
		return err
	}
	if err := publishJSONL(s.dir, "index.jsonl", index, manifest.Files); err != nil {
		return err
	}
	if len(audits) != 0 || slices.Contains(manifest.Params.Types, "audit") {
		if err := publishJSONL(s.dir, "audit.jsonl", audits, manifest.Files); err != nil {
			return err
		}
	}
	if err := atomicWrite(filepath.Join(s.dir, "SCHEMA.md"), func(w io.Writer) error {
		_, err := io.WriteString(w, schema)
		return err
	}); err != nil {
		return fmt.Errorf("write schema: %w", err)
	}
	manifest.Files["SCHEMA.md"] = activity.OutputFile{Bytes: int64(len(schema))}
	return atomicWrite(filepath.Join(s.dir, "manifest.json"), func(w io.Writer) error {
		return writeManifest(w, manifest)
	})
}

func publishJSONL[T any](dir, name string, entries []T, files map[string]activity.OutputFile) error {
	path := filepath.Join(dir, name)
	if err := writeJSONL(path, entries); err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	files[name] = activity.OutputFile{Records: len(entries), Bytes: info.Size()}
	return nil
}

// The manifest includes its own byte length. Only the digit count of that
// length can change the encoding size, so this converges in a few iterations.
func writeManifest(w io.Writer, manifest activity.Manifest) error {
	manifest.Files["manifest.json"] = activity.OutputFile{Records: 1}
	for {
		data, err := json.MarshalIndent(manifest, "", "  ")
		if err != nil {
			return err
		}
		size := int64(len(data)) + 1
		if manifest.Files["manifest.json"].Bytes == size {
			_, err := w.Write(append(data, '\n'))
			return err
		}
		manifest.Files["manifest.json"] = activity.OutputFile{Records: 1, Bytes: size}
	}
}

var outputTypes = map[string][]string{
	"pr": {"pr_opened"}, "issue": {"issue_opened"}, "review": {"pr_review"},
	"comment": {"issue_comment", "pr_review_comment"}, "commit": {"commit"},
	"audit": {"audit"}, "discussion": {"discussion_opened", "discussion_comment"},
}

func (s *Store) assembleActivities() ([]activity.Activity, error) {
	type mergedEntry struct {
		activity activity.Activity
		payload  string
		priority int
		sources  []string
	}
	merged := make(map[string]mergedEntry)
	for id, task := range s.tasks {
		if task.Status != activity.Done {
			continue
		}
		if err := readJSONL(s.spoolPath(id), func(entry activity.Activity) error {
			if entry.ID == "" {
				return errors.New("spool contains an activity with no ID")
			}
			entry.OccurredAt = entry.OccurredAt.UTC()
			existing := merged[entry.ID]
			existing.sources = append(existing.sources, entry.Sources...)
			entry.Sources = nil
			payload, err := json.Marshal(entry)
			if err != nil {
				return err
			}
			// Choose a stable payload even when two sources disagree.
			priority := commitPriority(entry)
			if existing.payload == "" || priority > existing.priority || (priority == existing.priority && string(payload) < existing.payload) {
				existing.priority = priority
				existing.activity = entry
				existing.payload = string(payload)
			}
			merged[entry.ID] = existing
			return nil
		}); err != nil {
			return nil, fmt.Errorf("read completed spool: %w", err)
		}
	}
	entries := make([]activity.Activity, 0, len(merged))
	for _, entry := range merged {
		entry.activity.Sources = sortedSet(entry.sources)
		entries = append(entries, entry.activity)
	}
	slices.SortFunc(entries, func(a, b activity.Activity) int {
		if order := a.OccurredAt.Compare(b.OccurredAt); order != 0 {
			return order
		}
		return cmp.Compare(a.ID, b.ID)
	})
	if err := annotateCommitLinks(entries); err != nil {
		return nil, err
	}
	return entries, nil
}

func runDir(out, host string, params activity.Params) (string, error) {
	host = strings.ToLower(host)
	params.User = strings.ToLower(params.User)
	if !safeComponent(host) || !safeComponent(params.User) {
		return "", errors.New("invalid host or user for run directory")
	}
	params.From, params.To = params.From.UTC(), params.To.UTC()
	if params.From.IsZero() || !params.From.Before(params.To) {
		return "", errors.New("invalid run interval")
	}
	params.Enterprise = strings.ToLower(params.Enterprise)
	params.Orgs = canonicalNames(params.Orgs)
	params.Repos = canonicalNames(params.Repos)
	params.Types = sortedSet(params.Types)
	data, err := json.Marshal(params)
	if err != nil {
		return "", err
	}
	// Version the collection state independently of the public schema.
	const collectionVersion = "audit-output-v4"
	sum := sha256.Sum256(append([]byte(collectionVersion+"\x00"), data...))
	const timestamp = "20060102T150405Z"
	window := fmt.Sprintf("%s_%s_%x", params.From.Format(timestamp), params.To.Format(timestamp), sum[:12])
	return filepath.Join(out, host, params.User, window), nil
}

func safeComponent(value string) bool {
	return value != "" && value != "." && value != ".." && !strings.HasSuffix(value, ".") &&
		!strings.ContainsFunc(value, func(r rune) bool {
			return !strings.ContainsRune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_.", r)
		})
}

func canonicalNames(names []string) []string {
	canonical := make([]string, len(names))
	for i, name := range names {
		canonical[i] = strings.ToLower(name)
	}
	return sortedSet(canonical)
}

func sortedSet(values []string) []string {
	result := make([]string, len(values))
	copy(result, values)
	slices.Sort(result)
	return slices.Compact(result)
}

func validateTask(task activity.Task) error {
	if task.ID == "" || task.Requests < 0 || task.Items < 0 {
		return errors.New("invalid task ID or counts")
	}
	switch task.Status {
	case activity.Pending, activity.Done:
		return nil
	case activity.Failed, activity.Skipped:
		if strings.TrimSpace(task.Reason) == "" {
			return errors.New("failed or skipped task requires a reason")
		}
		return nil
	default:
		return errors.New("invalid task status")
	}
}

func (s *Store) saveTask(task activity.Task) error {
	tasks := make([]activity.Task, 0, len(s.tasks)+1)
	for id, previous := range s.tasks {
		if id != task.ID {
			tasks = append(tasks, previous)
		}
	}
	tasks = append(tasks, task)
	slices.SortFunc(tasks, func(a, b activity.Task) int { return cmp.Compare(a.ID, b.ID) })
	if err := writeJSONL(s.statePath("tasks.jsonl"), tasks); err != nil {
		return fmt.Errorf("write checkpoints: %w", err)
	}
	s.tasks[task.ID] = task
	return nil
}

func (s *Store) statePath(parts ...string) string {
	return filepath.Join(append([]string{s.dir, "state"}, parts...)...)
}

func (s *Store) spoolPath(id string) string {
	// Plan IDs can contain separators and exceed the filename limit.
	if !safeComponent(id) || len(id) > 120 || id != strings.ToLower(id) {
		id = fmt.Sprintf("~%x", sha256.Sum256([]byte(id)))
	}
	return s.statePath("spool", id+".jsonl")
}

func writeJSONL[T any](path string, values []T) error {
	return atomicWrite(path, func(w io.Writer) error {
		encoder := json.NewEncoder(w)
		for _, value := range values {
			if err := encoder.Encode(value); err != nil {
				return err
			}
		}
		return nil
	})
}

func readJSONL[T any](path string, visit func(T) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	decoder := json.NewDecoder(f)
	for {
		var value T
		err := decoder.Decode(&value)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := visit(value); err != nil {
			return err
		}
	}
}

func atomicWrite(path string, write func(io.Writer) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".write-")
	if err != nil {
		return err
	}
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
	}()
	if err := write(tmp); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
