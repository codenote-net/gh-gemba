package ghclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/cli/go-gh/v2/pkg/api"
)

// PageInfo holds the continuation returned by a GraphQL connection.
type PageInfo struct {
	HasNextPage bool   `json:"hasNextPage"`
	EndCursor   string `json:"endCursor"`
}

// GraphQLError reports failed fields, including when the response contains data.
type GraphQLError struct {
	Partial bool
	Fields  []GraphQLFieldError
}

// GraphQLFieldError identifies a failed field without a raw server message.
type GraphQLFieldError struct {
	Type string
	Path []any
}

func (e *GraphQLError) Error() string {
	if e.Partial {
		return fmt.Sprintf("GitHub GraphQL response contains partial data and %d error(s)", len(e.Fields))
	}
	return fmt.Sprintf("GitHub GraphQL request failed with %d error(s)", len(e.Fields))
}

type graphResponse struct {
	Data   json.RawMessage        `json:"data"`
	Errors []api.GraphQLErrorItem `json:"errors"`
}

// GraphQL executes a query and decodes its data into dst, including partial
// data when a GraphQLError is returned.
func (c *Client) GraphQL(ctx context.Context, query string, variables map[string]any, dst any) error {
	r, err := c.query(ctx, query, variables, nil)
	if dst != nil && r.graph != nil && hasGraphData(r.graph.Data) {
		if decodeErr := json.Unmarshal(r.graph.Data, dst); decodeErr != nil {
			err = errors.Join(err, errors.New("decode GitHub GraphQL data"))
		}
	}
	return err
}

// PaginateGraphQL uses first and after variables for one connection. The
// callback consumes a complete page and returns its cursor. A retryable
// resource limit or timeout reduces first for subsequent attempts and pages.
func (c *Client) PaginateGraphQL(ctx context.Context, query string, variables map[string]any, first int, visit func(json.RawMessage) (PageInfo, error)) error {
	if first < 1 || visit == nil {
		return errors.New("GraphQL pagination requires a page size and callback")
	}
	params := make(map[string]any, len(variables)+2)
	maps.Copy(params, variables)
	params["first"], params["after"] = first, variables["after"]
	seen := make(map[string]bool)
	if start, ok := params["after"].(string); ok {
		seen[start] = true
	}
	shrink := func() {
		first = max(1, first/2)
		params["first"] = first
	}
	for {
		r, err := c.query(ctx, query, params, shrink)
		if err != nil {
			return err
		}
		info, err := visit(r.graph.Data)
		if err != nil {
			return err
		}
		if !info.HasNextPage {
			return nil
		}
		if info.EndCursor == "" || seen[info.EndCursor] {
			return errors.New("GitHub GraphQL pagination did not advance")
		}
		seen[info.EndCursor] = true
		params["after"] = info.EndCursor
	}
}

func (c *Client) query(ctx context.Context, query string, variables map[string]any, shrink func()) (reply, error) {
	endpoint := c.base.ResolveReference(&url.URL{Path: "/graphql"})
	return c.run(ctx, func() (reply, error) {
		body, err := json.Marshal(map[string]any{"query": query, "variables": variables})
		if err != nil {
			return reply{}, errors.New("encode GitHub GraphQL request")
		}
		r, err := c.request(ctx, http.MethodPost, endpoint, body)
		if err != nil || r.status < 200 || r.status >= 300 {
			return r, err
		}
		var response graphResponse
		if err := json.Unmarshal(r.body, &response); err != nil {
			return r, errors.New("decode GitHub GraphQL response")
		}
		if !hasGraphData(response.Data) && len(response.Errors) == 0 {
			return r, errors.New("GitHub GraphQL response has no data or errors")
		}
		r.graph = &response
		_, _, hasHeaders := quotaHeaders(r.header)
		c.observeGraphQLQuota(response.Data, hasHeaders)
		return r, nil
	}, shrink)
}

func (c *Client) observeGraphQLQuota(data json.RawMessage, hasHeaders bool) {
	var result struct {
		RateLimit *struct {
			Cost      int       `json:"cost"`
			Remaining *int      `json:"remaining"`
			ResetAt   time.Time `json:"resetAt"`
		} `json:"rateLimit"`
	}
	if json.Unmarshal(data, &result) != nil || result.RateLimit == nil {
		return
	}
	observed := result.RateLimit
	q := c.transport.quota(graphql)
	if observed.Cost > 0 {
		q.lastCost = observed.Cost
	}
	if !hasHeaders && observed.Remaining != nil && *observed.Remaining >= 0 && !observed.ResetAt.IsZero() {
		q.remaining, q.reset = *observed.Remaining, observed.ResetAt
	}
}

func hasGraphData(data json.RawMessage) bool {
	return len(data) != 0 && !bytes.Equal(data, []byte("null"))
}

func (c *Client) classifyGraphQL(r reply, retries int) (retryPolicy, error) {
	failure := &GraphQLError{Partial: hasGraphData(r.graph.Data)}
	rateLimited, secondary, resourceLimited := false, false, false
	for _, field := range r.graph.Errors {
		failure.Fields = append(failure.Fields, GraphQLFieldError{Type: field.Type, Path: field.Path})
		code, _ := field.Extensions["code"].(string)
		for _, category := range []string{field.Type, code} {
			category = strings.ToUpper(category)
			rateLimited = rateLimited || slices.Contains(c.config.GraphQLRateErrors, category)
			resourceLimited = resourceLimited || slices.Contains(c.config.GraphQLResourceErrors, category)
		}
		secondary = secondary || isSecondary(field.Message)
	}
	if retry := c.rateRetry(r, retries, rateLimited || secondary); retry.retry {
		return retry, failure
	}
	if resourceLimited {
		retry := c.backoff(c.config.RetryBackoff, retries, "GraphQL resource limit retry")
		retry.shrink = true
		return retry, failure
	}
	return retryPolicy{}, failure
}
