package ghclient

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	remainingHeader = "X-RateLimit-Remaining"
	resetHeader     = "X-RateLimit-Reset"
	resourceHeader  = "X-RateLimit-Resource"
	retryHeader     = "Retry-After"
)

type bucket string

const (
	core    bucket = "core"
	search  bucket = "search"
	graphql bucket = "graphql"
	audit   bucket = "audit_log"
)

type quota struct {
	lastStart time.Time
	remaining int
	reset     time.Time
	lastCost  int
}

type rateTransport struct {
	config           Config
	next             http.RoundTripper
	buckets          map[bucket]*quota
	blocked          time.Time
	reason           string
	requests         int
	requestsByBucket map[string]int
	partialSSO       int
	waited           time.Duration
}

// The caller holds the client's request slot through the entire response body.
func (t *rateTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resource := pathBucket(req.URL.Path)
	q := t.quota(resource)
	until, reason := t.blocked, t.reason
	var interval time.Duration
	switch resource {
	case search:
		interval = t.config.SearchInterval
	case audit:
		interval = t.config.AuditInterval
	}
	if paced := q.lastStart.Add(interval); paced.After(until) {
		until, reason = paced, string(resource)+" request spacing"
	}
	if (q.remaining == 0 || q.remaining < max(t.config.Reserve, q.lastCost)) && q.reset.After(until) {
		until, reason = q.reset, string(resource)+" quota reset"
	}
	if err := t.wait(req.Context(), until, reason); err != nil {
		return nil, err
	}
	q.lastStart = t.config.Now()
	t.requests++
	if t.requestsByBucket == nil {
		t.requestsByBucket = make(map[string]int)
	}
	t.requestsByBucket[string(resource)]++
	resp, err := t.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	actual := responseBucket(req.URL.Path, resp.Header)
	if actual != resource {
		t.requestsByBucket[string(resource)]--
		t.requestsByBucket[string(actual)]++
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 && partialSSO(resp.Header.Get(t.config.SSOHeader)) {
		t.partialSSO++
	}
	observed := t.quota(actual)
	observed.lastStart = q.lastStart
	if remaining, reset, ok := quotaHeaders(resp.Header); ok {
		observed.remaining, observed.reset = remaining, reset
	}
	return resp, nil
}

func pathBucket(path string) bucket {
	switch {
	case path == "/graphql":
		return graphql
	case path == "/search" || strings.HasPrefix(path, "/search/"):
		return search
	case strings.HasSuffix(path, "/audit-log"):
		return audit
	default:
		return core
	}
}

func responseBucket(path string, headers http.Header) bucket {
	resource := bucket(headers.Get(resourceHeader))
	switch resource {
	case core, search, graphql, audit:
		return resource
	default:
		return pathBucket(path)
	}
}

func quotaHeaders(headers http.Header) (int, time.Time, bool) {
	remaining, remainingErr := strconv.Atoi(headers.Get(remainingHeader))
	reset, resetErr := strconv.ParseInt(headers.Get(resetHeader), 10, 64)
	return remaining, time.Unix(reset, 0), remainingErr == nil && remaining >= 0 && resetErr == nil && reset > 0
}

func (t *rateTransport) quota(resource bucket) *quota {
	q := t.buckets[resource]
	if q == nil {
		q = &quota{}
		t.buckets[resource] = q
	}
	return q
}

func (t *rateTransport) block(until time.Time, reason string) {
	if until.After(t.blocked) {
		t.blocked, t.reason = until, reason
	}
}

func (t *rateTransport) wait(ctx context.Context, until time.Time, reason string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	start := t.config.Now()
	if delay := until.Sub(start); delay > 0 {
		_, _ = fmt.Fprintf(t.config.WaitLog, "Waiting for %s until %s\n", reason, until.UTC().Format(time.RFC3339Nano))
		err := t.config.Sleep(ctx, delay)
		t.waited += max(0, t.config.Now().Sub(start))
		if err != nil {
			return err
		}
	}
	return ctx.Err()
}

func sleep(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
