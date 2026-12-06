package cmd

import (
	"io"
	"strings"
	"testing"
	"time"

	"github.com/codenote-net/gh-gemba/internal/ghclient"
)

func TestActivityCollectValidation(t *testing.T) {
	base := []string{"--user", "octocat", "--from", "2017-10-01", "--to", "2017-10-02", "--repo", "acme/api"}
	tests := []struct {
		args []string
		want string
	}{
		{base[2:], `required flag(s) "user" not set`},
		{append([]string{"--user", "octocat"}, base[4:]...), `required flag(s) "from" not set`},
		{append(append([]string{}, base[:4]...), base[6:]...), `required flag(s) "to" not set`},
		{base[:6], "at least one --repo"},
		{[]string{"--org=acme"}, "--org is not supported yet"},
		{append(append([]string{}, base...), "--user="), "--user requires a GitHub login"},
		{append(append([]string{}, base...), "--repo=acme"), "owner/repo"},
		{append(append([]string{}, base...), "--types=pr,review"), `activity type "review" is not supported yet`},
		{append(append([]string{}, base...), "--types="), "--types requires"},
		{append(append([]string{}, base...), "--from=2017-02-30"), "--from must be a date"},
		{append(append([]string{}, base...), "--to=2017-10-02T00:00:00"), "--to must be a date"},
		{append(append([]string{}, base...), "--from=2017-10-01T09:00:00+09:00", "--to=2017-10-01"), "--from must be earlier than --to"},
	}
	for _, name := range []string{"enterprise=acme-inc", "org=acme", "dry-run=false", "raw", "strict", "body-max-bytes=0"} {
		flag, _, _ := strings.Cut(name, "=")
		tests = append(tests, struct {
			args []string
			want string
		}{append(append([]string{}, base...), "--"+name), "--" + flag + " is not supported yet"})
	}
	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			command := newActivityCollectCommand("test", func(io.Writer) (*ghclient.Client, error) {
				t.Fatal("invalid input opened the API client")
				return nil, nil
			})
			command.SetArgs(tt.args)
			command.SetErr(io.Discard)
			if err := command.ExecuteContext(t.Context()); ExitCode(err) != 1 || !strings.Contains(err.Error(), tt.want) {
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
