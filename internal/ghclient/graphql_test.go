package ghclient

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const paginationQuery = `query($first:Int!, $after:String) {
  repository(owner:"acme", name:"api") {
    issues(first:$first, after:$after) { nodes { number } pageInfo { hasNextPage endCursor } }
  }
  rateLimit { cost remaining resetAt }
}`

func TestGraphQLPaginationAndAdaptivePageSize(t *testing.T) {
	var calls atomic.Int32
	client, clock := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query     string `json:"query"`
			Variables struct {
				First int     `json:"first"`
				After *string `json:"after"`
			} `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if req.Query != paginationQuery || r.Method != http.MethodPost {
			t.Error("unexpected GraphQL request")
		}
		switch calls.Add(1) {
		case 1:
			if req.Variables.First != 8 || req.Variables.After != nil {
				t.Error("wrong first request")
			}
			jsonReply(w, 200, `{"data":null,"errors":[{"extensions":{"code":"TEST_RESOURCE_LIMIT"}}]}`)
		case 2:
			if req.Variables.First != 4 || req.Variables.After != nil {
				t.Error("resource limit did not halve the first page")
			}
			jsonReply(w, http.StatusBadGateway, "{}")
		case 3:
			if req.Variables.First != 2 || req.Variables.After != nil {
				t.Error("timeout did not halve the first page again")
			}
			jsonReply(w, 200, `{"data":{"repository":{"issues":{"nodes":[{"number":1}],"pageInfo":{"hasNextPage":true,"endCursor":"opaque,cursor"}}}}}`)
		case 4:
			if req.Variables.First != 2 || req.Variables.After == nil || *req.Variables.After != "opaque,cursor" {
				t.Error("wrong continuation")
			}
			jsonReply(w, 200, `{"data":{"repository":{"issues":{"nodes":[{"number":2}],"pageInfo":{"hasNextPage":false}}}}}`)
		default:
			t.Error("unexpected extra page")
			w.WriteHeader(http.StatusBadRequest)
		}
	}, func(config *Config) { config.GraphQLResourceErrors = []string{"TEST_RESOURCE_LIMIT"} })

	var numbers []int
	variables := map[string]any{"first": 100}
	err := client.PaginateGraphQL(t.Context(), paginationQuery, variables, 8, func(body json.RawMessage) (PageInfo, error) {
		var data struct {
			Repository struct {
				Issues struct {
					Nodes    []struct{ Number int }
					PageInfo PageInfo
				}
			}
		}
		if err := json.Unmarshal(body, &data); err != nil {
			return PageInfo{}, err
		}
		for _, issue := range data.Repository.Issues.Nodes {
			numbers = append(numbers, issue.Number)
		}
		return data.Repository.Issues.PageInfo, nil
	})
	must(t, err)
	if !slices.Equal(numbers, []int{1, 2}) || calls.Load() != 4 || len(clock.waits) != 2 ||
		len(variables) != 1 || variables["first"] != 100 {
		t.Fatalf("records = %v, requests = %d, waits = %v, variables = %v", numbers, calls.Load(), clock.waits, variables)
	}
}

func TestGraphQLPartialDataAndErrors(t *testing.T) {
	var calls atomic.Int32
	client, clock := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		jsonReply(w, 200, fmt.Sprintf(`{"data":{"visible":42,"missing":null},"errors":[{"type":"FORBIDDEN","path":["missing"],"message":%q}]}`, testToken))
	}, nil)
	var data struct{ Visible int }
	err := client.GraphQL(t.Context(), "query { visible missing }", nil, &data)
	var partial *GraphQLError
	if !errors.As(err, &partial) || !partial.Partial || data.Visible != 42 || len(partial.Fields) != 1 ||
		partial.Fields[0].Type != "FORBIDDEN" || !slices.Equal(partial.Fields[0].Path, []any{"missing"}) ||
		strings.Contains(err.Error(), testToken) || calls.Load() != 1 || len(clock.waits) != 0 {
		t.Fatalf("partial error = %+v, err = %v, data = %+v, calls = %d, waits = %v", partial, err, data, calls.Load(), clock.waits)
	}
	err = client.PaginateGraphQL(t.Context(), paginationQuery, nil, 10, func(json.RawMessage) (PageInfo, error) {
		t.Error("partial page was passed to the visitor")
		return PageInfo{}, nil
	})
	if !errors.As(err, &partial) || calls.Load() != 2 {
		t.Fatalf("paginated partial error = %v, calls = %d", err, calls.Load())
	}
}

func TestGraphQLPrimaryLimitInSuccessfulHTTPResponse(t *testing.T) {
	var calls atomic.Int32
	client, clock := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			jsonReply(w, 200, `{"data":{"rateLimit":{"cost":1,"remaining":0,"resetAt":"2026-12-06T12:00:13Z"}},"errors":[{"type":"TEST_RATE_LIMIT"}]}`)
			return
		}
		quotaReply(w, "graphql", 20, epoch.Add(time.Hour))
		jsonReply(w, 200, `{"data":{"rateLimit":{"cost":3,"remaining":0,"resetAt":"2026-12-06T13:00:00Z"}}}`)
	}, func(config *Config) { config.GraphQLRateErrors = []string{"TEST_RATE_LIMIT"} })
	var payload struct{ RateLimit struct{ Cost int } }
	must(t, client.GraphQL(t.Context(), "query { rateLimit { cost remaining resetAt } }", nil, &payload))
	must(t, client.GraphQL(t.Context(), "query { rateLimit { cost remaining resetAt } }", nil, &payload))
	if !slices.Equal(clock.waits, []time.Duration{13 * time.Second}) || payload.RateLimit.Cost != 3 || calls.Load() != 3 {
		t.Fatalf("waits = %v, cost = %d, calls = %d", clock.waits, payload.RateLimit.Cost, calls.Load())
	}
}

func TestGraphQLPaginationRequiresProgress(t *testing.T) {
	var calls atomic.Int32
	client, _ := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		jsonReply(w, 200, `{"data":{}}`)
	}, nil)
	err := client.PaginateGraphQL(t.Context(), paginationQuery, nil, 1, func(json.RawMessage) (PageInfo, error) {
		return PageInfo{HasNextPage: true, EndCursor: "cursor"}, nil
	})
	if err == nil || calls.Load() != 2 {
		t.Fatalf("pagination error = %v, calls = %d", err, calls.Load())
	}
}

func TestGraphQLPacingUsesObservedCost(t *testing.T) {
	client, clock := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		quotaReply(w, "graphql", 20, epoch.Add(12*time.Second))
		jsonReply(w, 200, `{"data":{"rateLimit":{"cost":25,"remaining":1000,"resetAt":"2026-12-06T13:00:00Z"}}}`)
	}, nil)
	for range 2 {
		must(t, client.GraphQL(t.Context(), "query { rateLimit { cost remaining resetAt } }", nil, nil))
	}
	if !slices.Equal(clock.waits, []time.Duration{12 * time.Second}) {
		t.Fatalf("waits = %v, want one wait based on header quota and GraphQL cost", clock.waits)
	}
}
