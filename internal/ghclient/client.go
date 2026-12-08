// Package ghclient provides serialized, read-only access to the GitHub API.
package ghclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/cli/go-gh/v2/pkg/api"
)

// Config controls pacing and retries. Start with DefaultConfig and override as needed.
type Config struct {
	// Reserve is the minimum remaining quota required to start another request.
	Reserve          int
	SearchInterval   time.Duration
	AuditInterval    time.Duration
	MaxRetries       int
	RetryBackoff     time.Duration
	SecondaryBackoff time.Duration
	MaxBackoff       time.Duration
	// SSOHeader identifies SSO authorization requirements. Empty disables detection.
	SSOHeader string
	// GraphQL error types also match extensions.code and are compared in uppercase.
	GraphQLRateErrors      []string
	GraphQLResourceErrors  []string
	GraphQLTimeoutStatuses []int
	WaitLog                io.Writer
	Now                    func() time.Time
	Sleep                  func(context.Context, time.Duration) error
	// Transport overrides the underlying network transport.
	Transport http.RoundTripper
}

// DefaultConfig returns the GitHub.com client defaults.
func DefaultConfig() Config {
	return Config{
		Reserve: 10, MaxRetries: 5,
		SearchInterval: 2100 * time.Millisecond, AuditInterval: 2100 * time.Millisecond,
		RetryBackoff: time.Second, SecondaryBackoff: time.Minute, MaxBackoff: 5 * time.Minute,
		SSOHeader: "X-GitHub-SSO", WaitLog: io.Discard, Now: time.Now, Sleep: sleep,
		GraphQLRateErrors:      []string{"RATE_LIMITED", "RATE_LIMIT"},
		GraphQLResourceErrors:  []string{"RESOURCE_LIMITED", "TIMEOUT", "MAX_NODE_LIMIT_EXCEEDED"},
		GraphQLTimeoutStatuses: []int{http.StatusBadGateway, http.StatusGatewayTimeout},
	}
}

// Client makes authenticated API requests using one shared rate budget.
type Client struct {
	base      *url.URL
	http      *http.Client
	config    Config
	transport *rateTransport
	inFlight  chan struct{}
}

// New uses GitHub CLI authentication for github.com.
func New(config Config) (*Client, error) {
	return newClient(config, &url.URL{Scheme: "https", Host: "api.github.com"},
		api.ClientOptions{Host: "github.com", Transport: config.Transport})
}

// Stats records actual attempts, elapsed wait time, and the last observed quotas.
type Stats struct {
	Requests         int
	Waited           time.Duration
	CoreRemaining    *int
	SearchRemaining  *int
	GraphQLRemaining *int
	AuditRemaining   *int
	RequestsByBucket map[string]int
	PartialSSO       int
}

// Stats returns a snapshot after any in-flight operation completes.
func (c *Client) Stats() Stats {
	c.inFlight <- struct{}{}
	defer func() { <-c.inFlight }()
	s := Stats{Requests: c.transport.requests, Waited: c.transport.waited,
		RequestsByBucket: maps.Clone(c.transport.requestsByBucket), PartialSSO: c.transport.partialSSO}
	if q := c.transport.quota(core); !q.reset.IsZero() {
		value := q.remaining
		s.CoreRemaining = &value
	}
	if q := c.transport.quota(search); !q.reset.IsZero() {
		value := q.remaining
		s.SearchRemaining = &value
	}
	if q := c.transport.quota(graphql); !q.reset.IsZero() {
		value := q.remaining
		s.GraphQLRemaining = &value
	}
	if q := c.transport.quota(audit); !q.reset.IsZero() {
		value := q.remaining
		s.AuditRemaining = &value
	}
	return s
}

func newClient(config Config, base *url.URL, opts api.ClientOptions) (*Client, error) {
	if config.Reserve < 0 || config.SearchInterval < 0 || config.AuditInterval < 0 ||
		config.MaxRetries < 0 || config.RetryBackoff <= 0 || config.SecondaryBackoff <= 0 ||
		config.MaxBackoff < config.RetryBackoff || config.MaxBackoff < config.SecondaryBackoff {
		return nil, errors.New("invalid API rate or retry configuration")
	}
	if config.Now == nil || config.Sleep == nil {
		return nil, errors.New("API client requires a clock and sleep function")
	}
	if config.WaitLog == nil {
		config.WaitLog = io.Discard
	}
	config.GraphQLRateErrors = slices.Clone(config.GraphQLRateErrors)
	config.GraphQLResourceErrors = slices.Clone(config.GraphQLResourceErrors)
	config.GraphQLTimeoutStatuses = slices.Clone(config.GraphQLTimeoutStatuses)
	transport := &rateTransport{config: config, next: opts.Transport, buckets: make(map[bucket]*quota)}
	if transport.next == nil {
		transport.next = http.DefaultTransport
	}
	opts.Transport = transport
	opts.LogIgnoreEnv = true
	opts.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 || !sameOrigin(base, req.URL) {
			return http.ErrUseLastResponse
		}
		return nil
	}
	httpClient, err := api.NewHTTPClient(opts)
	if err != nil {
		return nil, err
	}
	return &Client{base: base, http: httpClient, config: config, transport: transport, inFlight: make(chan struct{}, 1)}, nil
}

// SkipError identifies an unavailable resource that the caller can skip.
type SkipError struct {
	StatusCode       int
	RequiresSSO      bool
	AuthorizationURL string
}

func (e *SkipError) Error() string {
	if e.RequiresSSO {
		return fmt.Sprintf("GitHub API requires SSO authorization (HTTP %d)", e.StatusCode)
	}
	return fmt.Sprintf("GitHub API resource unavailable (HTTP %d)", e.StatusCode)
}

// HTTPError identifies a failed HTTP request without including API response contents.
type HTTPError struct{ StatusCode int }

func (e *HTTPError) Error() string {
	if e.StatusCode == http.StatusUnauthorized {
		return "GitHub API authentication failed (HTTP 401)"
	}
	return fmt.Sprintf("GitHub API request failed (HTTP %d)", e.StatusCode)
}

// REST sends a GET, decodes the JSON into dst, and returns response headers.
func (c *Client) REST(ctx context.Context, path string, dst any) (http.Header, error) {
	endpoint, err := c.resolve(c.base, path)
	if err != nil {
		return nil, err
	}
	response, err := c.get(ctx, endpoint, dst)
	return response.header, err
}

func (c *Client) get(ctx context.Context, endpoint *url.URL, dst any) (reply, error) {
	response, err := c.run(ctx, func() (reply, error) { return c.request(ctx, http.MethodGet, endpoint, nil) }, nil)
	if err != nil {
		return response, err
	}
	if dst != nil && len(response.body) != 0 {
		if err := json.Unmarshal(response.body, dst); err != nil {
			return response, errors.New("decode GitHub REST response")
		}
	}
	return response, nil
}

type reply struct {
	status   int
	header   http.Header
	body     json.RawMessage
	resource bucket
	endpoint *url.URL
	graph    *graphResponse
}

type requestFailure struct{ timeout bool }

func (*requestFailure) Error() string { return "GitHub API network request failed" }

func (c *Client) request(ctx context.Context, method string, endpoint *url.URL, body []byte) (reply, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return reply{}, errors.New("build GitHub API request")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		var requestErr *url.Error
		return reply{}, &requestFailure{timeout: errors.As(err, &requestErr) && requestErr.Timeout()}
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if resp.Request != nil {
		endpoint = resp.Request.URL
	}
	r := reply{status: resp.StatusCode, header: resp.Header, body: data,
		resource: responseBucket(endpoint.Path, resp.Header), endpoint: endpoint}
	if err != nil && (r.status >= 200 && r.status < 300) {
		var timed interface{ Timeout() bool }
		return r, &requestFailure{timeout: errors.As(err, &timed) && timed.Timeout()}
	}
	return r, nil
}

func (c *Client) resolve(base *url.URL, path string) (*url.URL, error) {
	ref, err := url.Parse(path)
	if err != nil {
		return nil, errors.New("invalid GitHub API URL")
	}
	endpoint := base.ResolveReference(ref)
	if !sameOrigin(c.base, endpoint) || endpoint.User != nil || endpoint.Fragment != "" {
		return nil, errors.New("invalid GitHub API origin or URL")
	}
	return endpoint, nil
}

func sameOrigin(a, b *url.URL) bool {
	return a.Scheme == b.Scheme && strings.EqualFold(a.Host, b.Host) && b.User == nil
}
