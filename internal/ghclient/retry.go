package ghclient

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

type retryPolicy struct {
	retry  bool
	shrink bool
	shared bool
	until  time.Time
	reason string
}

func (c *Client) run(ctx context.Context, attempt func() (reply, error), shrink func()) (reply, error) {
	select {
	case c.inFlight <- struct{}{}:
		defer func() { <-c.inFlight }()
	case <-ctx.Done():
		return reply{}, ctx.Err()
	}

	for retries := 0; ; retries++ {
		if err := ctx.Err(); err != nil {
			return reply{}, err
		}
		r, err := attempt()
		if ctx.Err() != nil {
			return r, ctx.Err()
		}
		policy, failure := c.classify(r, err, retries)
		if policy.shared {
			c.transport.block(policy.until, policy.reason)
		}
		if !policy.retry || retries >= c.config.MaxRetries {
			return r, failure
		}
		if policy.shrink && shrink != nil {
			shrink()
		}
		if !policy.shared {
			if err := c.transport.wait(ctx, policy.until, policy.reason); err != nil {
				return r, err
			}
		}
	}
}

func (c *Client) classify(r reply, err error, retries int) (retryPolicy, error) {
	if err != nil {
		var network *requestFailure
		if errors.As(err, &network) {
			retry := c.backoff(c.config.RetryBackoff, retries, "network retry")
			retry.shrink = network.timeout
			return retry, err
		}
		return retryPolicy{}, err
	}

	if r.status >= 200 && r.status < 300 {
		if r.graph != nil && len(r.graph.Errors) != 0 {
			return c.classifyGraphQL(r, retries)
		}
		return retryPolicy{}, nil
	}

	sso := r.header.Get(c.config.SSOHeader)
	if r.status == http.StatusForbidden && sso != "" && !partialSSO(sso) {
		return retryPolicy{}, &SkipError{StatusCode: r.status, RequiresSSO: true, AuthorizationURL: ssoURL(sso)}
	}
	failure := &HTTPError{StatusCode: r.status}
	switch r.status {
	case http.StatusForbidden, http.StatusTooManyRequests:
		var body struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(r.body, &body)
		secondary := r.status == http.StatusTooManyRequests || isSecondary(body.Message)
		if policy := c.rateRetry(r, retries, secondary); policy.retry {
			return policy, failure
		}
	case http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		retry := c.backoff(c.config.RetryBackoff, retries, "server retry")
		retry.shrink = slices.Contains(c.config.GraphQLTimeoutStatuses, r.status)
		return retry, failure
	}

	if r.status == http.StatusForbidden || r.status == http.StatusNotFound {
		return retryPolicy{}, &SkipError{StatusCode: r.status, RequiresSSO: sso != "" && !partialSSO(sso), AuthorizationURL: ssoURL(sso)}
	}
	return retryPolicy{}, failure
}

func (c *Client) rateRetry(r reply, retries int, secondary bool) retryPolicy {
	now := c.config.Now()
	until, hasRetryAfter := retryAfter(r.header.Get(retryHeader), now)
	q := c.transport.quota(r.resource)
	primary := q.remaining == 0 && q.reset.After(now)
	if hasRetryAfter {
		if primary && q.reset.After(until) {
			until = q.reset
		}
		return retryPolicy{retry: true, shared: true, until: until, reason: "GitHub rate limit (Retry-After)"}
	}
	if primary {
		return retryPolicy{retry: true, until: q.reset, reason: string(r.resource) + " quota reset"}
	}
	if secondary {
		retry := c.backoff(c.config.SecondaryBackoff, retries, "GitHub secondary rate limit")
		retry.shared = true
		return retry
	}
	return retryPolicy{}
}

func isSecondary(message string) bool {
	message = strings.ToLower(message)
	return strings.Contains(message, "secondary rate limit") || strings.Contains(message, "abuse detection")
}

func retryAfter(value string, now time.Time) (time.Time, bool) {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil && seconds >= 0 && seconds <= math.MaxInt64/int64(time.Second) {
		return now.Add(time.Duration(seconds) * time.Second), true
	}
	if until, err := http.ParseTime(value); err == nil {
		return until, true
	}
	return time.Time{}, false
}

func (c *Client) backoff(base time.Duration, attempt int, reason string) retryPolicy {
	limit := c.config.MaxBackoff
	delay := base
	for i := 0; i < attempt && delay < limit; i++ {
		delay += min(delay, limit-delay)
	}
	if jitter := min(delay/2, limit-delay); jitter > 0 {
		delay += time.Duration(rand.Int64N(int64(jitter)))
	}
	return retryPolicy{retry: true, until: c.config.Now().Add(delay), reason: reason}
}
