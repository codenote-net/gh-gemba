package cmd

import (
	"strings"
	"testing"
	"time"
)

func TestActivityCollectValidation(t *testing.T) {
	const notImplemented = "activity collection is not implemented yet"
	tests := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "Missing user",
			args: []string{"--from", "2017-10-01", "--to", "2017-10-02", "--org", "acme"},
			want: `required flag(s) "user" not set`,
		},
		{
			name: "Missing from",
			args: []string{"--user", "octocat", "--to", "2017-10-02", "--org", "acme"},
			want: `required flag(s) "from" not set`,
		},
		{
			name: "Missing to",
			args: []string{"--user", "octocat", "--from", "2017-10-01", "--org", "acme"},
			want: `required flag(s) "to" not set`,
		},
		{
			name: "Empty user",
			args: []string{"--user=", "--from", "2017-10-01", "--to", "2017-10-02", "--org", "acme"},
			want: "--user requires a GitHub login",
		},
		{
			name: "No scope",
			args: []string{"--user", "octocat", "--from", "2017-10-01", "--to", "2017-10-02"},
			want: "at least one scope is required",
		},
		{
			name: "Empty scopes",
			args: []string{"--user", "octocat", "--from", "2017-10-01", "--to", "2017-10-02", "--enterprise=", "--org=", "--repo="},
			want: "at least one scope is required",
		},
		{
			name: "Invalid from",
			args: []string{"--user", "octocat", "--from", "2017-02-30", "--to", "2017-10-02", "--org", "acme"},
			want: "--from must be a date",
		},
		{
			name: "Invalid to",
			args: []string{"--user", "octocat", "--from", "2017-10-01", "--to", "2017-10-02T00:00:00", "--org", "acme"},
			want: "--to must be a date",
		},
		{
			name: "Same instant with different offsets",
			args: []string{"--user", "octocat", "--from", "2017-10-01T09:00:00+09:00", "--to", "2017-10-01", "--org", "acme"},
			want: "--from must be earlier than --to",
		},
		{
			name: "Reversed interval",
			args: []string{"--user", "octocat", "--from", "2017-10-02", "--to", "2017-10-01", "--org", "acme"},
			want: "--from must be earlier than --to",
		},
		{
			name: "Date-only interval",
			args: []string{"--user", "octocat", "--from", "2017-10-01", "--to", "2017-10-02", "--enterprise", "acme"},
			want: notImplemented,
		},
		{
			name: "Offset interval with repeatable scopes",
			args: []string{
				"--user", "octocat", "--from", "2017-10-01T00:00:00+09:00", "--to", "2017-10-01T00:00:00Z",
				"--org", "acme", "--org", "example", "--repo", "acme/api", "--repo", "example/web",
			},
			want: notImplemented,
		},
		{
			name: "Repository-only scope",
			args: []string{"--user", "octocat", "--from", "2017-10-01", "--to", "2017-10-02", "--repo", "acme/api"},
			want: notImplemented,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			command := NewRootCommand("test")
			command.SetArgs(append([]string{"activity", "collect"}, tt.args...))
			if err := command.Execute(); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Execute() error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestParseTimeFlagUTC(t *testing.T) {
	tests := []struct {
		value string
		want  string
	}{
		{"2017-10-01", "2017-10-01T00:00:00Z"},
		{"2017-10-01T00:00:00Z", "2017-10-01T00:00:00Z"},
		{"2017-10-01T00:00:00+09:00", "2017-09-30T15:00:00Z"},
		{"2017-10-01T23:59:59.123-04:00", "2017-10-02T03:59:59.123Z"},
	}

	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			parsed, err := parseTimeFlag("from", tt.value)
			if err != nil {
				t.Fatal(err)
			}
			if got := parsed.Format(time.RFC3339Nano); got != tt.want || parsed.Location() != time.UTC {
				t.Fatalf("parseTimeFlag() = %s (%s), want %s (UTC)", got, parsed.Location(), tt.want)
			}
		})
	}
}
