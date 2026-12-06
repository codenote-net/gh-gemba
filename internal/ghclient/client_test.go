package ghclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cli/go-gh/v2/pkg/api"
)

var epoch = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

const testToken = "fictional-test-token"

type fakeClock struct {
	now   time.Time
	waits []time.Duration
	log   bytes.Buffer
}

func testClient(t *testing.T, handler http.HandlerFunc, configure func(*Config)) (*Client, *fakeClock) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	base, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	clock := &fakeClock{now: epoch}
	config := DefaultConfig()
	config.SearchInterval, config.AuditInterval = 0, 0
	config.Now = func() time.Time { return clock.now }
	config.Sleep = func(_ context.Context, d time.Duration) error {
		clock.waits = append(clock.waits, d)
		clock.now = clock.now.Add(d)
		return nil
	}
	config.WaitLog = &clock.log
	if configure != nil {
		configure(&config)
	}
	client, err := newClient(config, base, api.ClientOptions{Host: base.Hostname(), AuthToken: testToken})
	must(t, err)
	return client, clock
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func jsonReply(w http.ResponseWriter, code int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = fmt.Fprint(w, body)
}

func quotaReply(w http.ResponseWriter, resource string, remaining int, reset time.Time) {
	w.Header().Set(remainingHeader, fmt.Sprint(remaining))
	w.Header().Set(resetHeader, fmt.Sprint(reset.Unix()))
	w.Header().Set(resourceHeader, resource)
}

func TestProactiveQuotaWaitUsesOnlyTheMatchingBucket(t *testing.T) {
	resources := []struct {
		path string
		name string
	}{
		{"/repos/acme/api", "core"}, {"/search/issues", "search"},
		{"/graphql", "graphql"}, {"/orgs/acme/audit-log", "audit_log"},
	}
	for _, resource := range resources {
		t.Run(resource.name, func(t *testing.T) {
			var calls atomic.Int32
			client, clock := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "token "+testToken {
					t.Error("request was missing go-gh authentication")
				}
				if r.URL.Path == resource.path && calls.Add(1) == 1 {
					quotaReply(w, resource.name, 1, epoch.Add(8*time.Second))
				} else {
					quotaReply(w, string(pathBucket(r.URL.Path)), 100, epoch.Add(time.Hour))
				}
				jsonReply(w, 200, `{"data":{}}`)
			}, nil)
			call := func() {
				t.Helper()
				if resource.name == "graphql" {
					must(t, client.GraphQL(t.Context(), "query { viewer { login } }", nil, nil))
				} else {
					_, err := client.REST(t.Context(), resource.path, nil)
					must(t, err)
				}
			}
			call()
			unrelated := "/repos/acme/other"
			if resource.name == "core" {
				unrelated = "/search/issues"
			}
			_, err := client.REST(t.Context(), unrelated, nil)
			must(t, err)
			if len(clock.waits) != 0 {
				t.Fatalf("unrelated bucket waited: %v", clock.waits)
			}
			call()
			if !slices.Equal(clock.waits, []time.Duration{8 * time.Second}) {
				t.Fatalf("waits = %v", clock.waits)
			}
			stats := client.Stats()
			if stats.Requests != 3 || stats.Waited != 8*time.Second {
				t.Fatalf("stats = %+v", stats)
			}
			log := clock.log.String()
			if !strings.Contains(log, resource.name+" quota reset") || !strings.Contains(log, "2026-12-06T12:00:08Z") ||
				strings.Contains(log, testToken) || strings.Contains(log, "Authorization") {
				t.Fatalf("unexpected wait log %q", log)
			}
		})
	}
}

func TestSearchAndAuditSpacing(t *testing.T) {
	client, clock := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		jsonReply(w, 200, "[]")
	}, func(config *Config) {
		config.SearchInterval = 3 * time.Second
		config.AuditInterval = 5 * time.Second
	})
	for _, path := range []string{
		"/search/issues", "/orgs/acme/audit-log", "/search/commits", "/enterprises/acme-inc/audit-log",
	} {
		_, err := client.REST(t.Context(), path, nil)
		must(t, err)
	}
	if !slices.Equal(clock.waits, []time.Duration{3 * time.Second, 2 * time.Second}) {
		t.Fatalf("waits = %v", clock.waits)
	}
}

func TestRateLimitRetries(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		retryAfter string
		primary    bool
		message    string
		min, max   time.Duration
	}{
		{name: "403 retry-after", status: 403, retryAfter: "7", min: 7 * time.Second, max: 7 * time.Second},
		{name: "429 retry-after date", status: 429, retryAfter: epoch.Add(6 * time.Second).Format(http.TimeFormat), min: 6 * time.Second, max: 6 * time.Second},
		{name: "primary quota", status: 403, primary: true, min: 11 * time.Second, max: 11 * time.Second},
		{name: "both headers", status: 429, retryAfter: "2", primary: true, min: 11 * time.Second, max: 11 * time.Second},
		{name: "headerless secondary limit", status: 403, message: "You have exceeded a secondary rate limit", min: time.Minute, max: 90 * time.Second},
		{name: "429 without headers", status: 429, min: time.Minute, max: 90 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			client, clock := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
				if calls.Add(1) == 1 {
					if tt.retryAfter != "" {
						w.Header().Set(retryHeader, tt.retryAfter)
					}
					if tt.primary {
						quotaReply(w, "core", 0, epoch.Add(11*time.Second))
					}
					jsonReply(w, tt.status, fmt.Sprintf(`{"message":%q}`, tt.message))
					return
				}
				quotaReply(w, "core", 100, epoch.Add(time.Hour))
				jsonReply(w, 200, "{}")
			}, nil)
			_, err := client.REST(t.Context(), "/repos/acme/api", nil)
			must(t, err)
			if calls.Load() != 2 || len(clock.waits) != 1 || clock.waits[0] < tt.min || clock.waits[0] > tt.max {
				t.Fatalf("calls = %d, waits = %v, want one wait in [%s, %s]", calls.Load(), clock.waits, tt.min, tt.max)
			}
		})
	}
}

func TestRetryBudgetAndTransientFailures(t *testing.T) {
	tests := []struct {
		name     string
		statuses []int
		want     int
	}{
		{"server failures", []int{500, 502, 503, 504, 200}, 200},
		{"network error", []int{0, 200}, 200},
		{"retry limit", []int{500, 502, 503, 504, 503, 502, 200}, 502},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			client, clock := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
				index := int(calls.Add(1)) - 1
				if index >= len(tt.statuses) {
					t.Error("too many requests")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				status := tt.statuses[index]
				if status == 0 {
					panic(http.ErrAbortHandler)
				}
				jsonReply(w, status, "{}")
			}, nil)
			_, err := client.REST(t.Context(), "/repos/acme/api", nil)
			expectedCalls := len(tt.statuses)
			if tt.want == 200 {
				must(t, err)
			} else {
				var status *HTTPError
				if !errors.As(err, &status) || status.StatusCode != tt.want {
					t.Fatalf("request error = %v", err)
				}
				expectedCalls = 6
			}
			if calls.Load() != int32(expectedCalls) || len(clock.waits) != expectedCalls-1 {
				t.Fatalf("calls = %d, waits = %v", calls.Load(), clock.waits)
			}
			for i, delay := range clock.waits {
				base := time.Second << i
				if delay < base || delay >= base+base/2 {
					t.Fatalf("backoff %d = %s; want jittered delay from %s", i, delay, base)
				}
			}
		})
	}
}

func TestPermanentHTTPFailures(t *testing.T) {
	tests := []struct {
		code int
		sso  bool
		skip bool
	}{
		{401, false, false}, {403, false, true}, {403, true, true},
		{404, false, true}, {404, true, true}, {422, false, false},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%d/sso=%t", tt.code, tt.sso), func(t *testing.T) {
			var calls atomic.Int32
			client, clock := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				if tt.sso {
					w.Header().Set("X-Test-SSO", "required; url=https://example.invalid/authorize")
				}
				jsonReply(w, tt.code, fmt.Sprintf(`{"message":%q}`, testToken))
			}, func(conf *Config) { conf.SSOHeader = "X-Test-SSO" })
			_, err := client.REST(t.Context(), "/repos/acme/api", nil)
			if tt.skip {
				var skip *SkipError
				if !errors.As(err, &skip) || skip.StatusCode != tt.code || skip.RequiresSSO != tt.sso {
					t.Fatalf("skip classification = %+v, error = %v", skip, err)
				}
			} else {
				var failure *HTTPError
				if !errors.As(err, &failure) || failure.StatusCode != tt.code {
					t.Fatalf("HTTP classification = %v", err)
				}
			}
			if calls.Load() != 1 || len(clock.waits) != 0 || strings.Contains(err.Error(), testToken) {
				t.Fatalf("calls = %d, waits = %v, error = %v", calls.Load(), clock.waits, err)
			}
		})
	}
}

func TestCancelDuringPacingWait(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var calls atomic.Int32
	client, _ := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		quotaReply(w, "core", 0, epoch.Add(time.Hour))
		jsonReply(w, 200, "{}")
	}, func(c *Config) {
		c.Sleep = func(ctx context.Context, delay time.Duration) error {
			cancel()
			return sleep(ctx, delay)
		}
	})
	_, err := client.REST(t.Context(), "/repos/acme/api", nil)
	must(t, err)
	_, err = client.REST(ctx, "/repos/acme/api", nil)
	if !errors.Is(err, context.Canceled) || calls.Load() != 1 {
		t.Fatalf("canceled wait error = %v, calls = %d", err, calls.Load())
	}
}

type observedContext struct {
	context.Context
	selected chan struct{}
	once     sync.Once
}

func (c *observedContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.selected) })
	return c.Context.Done()
}

func TestRequestsSerializeThroughResponseBody(t *testing.T) {
	streaming, finish := make(chan struct{}), make(chan struct{})
	var finishOnce sync.Once
	release := func() { finishOnce.Do(func() { close(finish) }) }
	var calls atomic.Int32
	client, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/first" {
			w.WriteHeader(http.StatusOK)
			if err := http.NewResponseController(w).Flush(); err != nil {
				t.Error(err)
			}
			close(streaming)
			<-finish
			_, _ = fmt.Fprint(w, "{}")
			return
		}
		jsonReply(w, 200, "{}")
	}, nil)
	t.Cleanup(release)
	first := make(chan error, 1)
	go func() {
		_, err := client.REST(t.Context(), "/first", nil)
		first <- err
	}()
	<-streaming

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	queued := &observedContext{Context: ctx, selected: make(chan struct{})}
	second := make(chan error, 1)
	go func() {
		_, err := client.REST(queued, "/second", nil)
		second <- err
	}()
	<-queued.selected
	cancel()
	if err := <-second; !errors.Is(err, context.Canceled) || calls.Load() != 1 {
		t.Fatalf("queued request error = %v, calls = %d", err, calls.Load())
	}
	release()
	must(t, <-first)
	_, err := client.REST(t.Context(), "/second", nil)
	must(t, err)
	if calls.Load() != 2 {
		t.Fatalf("calls = %d", calls.Load())
	}
}

func TestRESTPagination(t *testing.T) {
	client, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("page") {
		case "":
			w.Header().Add("Link", `<?page=8>; rel="last"; title="a,b; rel=next"`)
			w.Header().Add("Link", `<?page=2&after=a,b>; rel="next"`)
			jsonReply(w, 200, "[1]")
		case "2":
			if r.URL.Query().Get("after") != "a,b" {
				t.Error("next link did not preserve the cursor")
			}
			jsonReply(w, 200, "[2,3]")
		default:
			t.Error("unexpected REST page")
		}
	}, nil)
	var values []int
	must(t, client.PaginateREST(t.Context(), "/repos/acme/api/issues", func(body json.RawMessage, _ http.Header) error {
		var page []int
		if err := json.Unmarshal(body, &page); err != nil {
			return err
		}
		values = append(values, page...)
		return nil
	}))
	if !slices.Equal(values, []int{1, 2, 3}) {
		t.Fatalf("records = %v", values)
	}
}

func TestRESTPaginationRejectsInvalidContinuation(t *testing.T) {
	for _, next := range []string{"/items", "https://example.invalid/items"} {
		t.Run(next, func(t *testing.T) {
			var calls atomic.Int32
			client, _ := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.Header().Set("Link", fmt.Sprintf(`<%s>; rel="next"`, next))
				jsonReply(w, 200, "[]")
			}, nil)
			err := client.PaginateREST(t.Context(), "/items", func(json.RawMessage, http.Header) error { return nil })
			if err == nil || calls.Load() != 1 {
				t.Fatalf("invalid continuation: err = %v, calls = %d", err, calls.Load())
			}
		})
	}
}
