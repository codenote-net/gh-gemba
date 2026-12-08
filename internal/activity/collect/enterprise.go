package collect

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/codenote-net/gh-gemba/internal/ghclient"
)

// ExpandEnterprise returns the member organizations visible to the credential.
func ExpandEnterprise(ctx context.Context, client *ghclient.Client, slug string) ([]string, error) {
	const query = `query($slug:String!, $first:Int!, $after:String) {
		enterprise(slug:$slug) {
			organizations(first:$first,after:$after) { nodes { login } pageInfo { hasNextPage endCursor } }
		}
		rateLimit { cost remaining resetAt }
	}`
	orgs := []string{}
	err := client.PaginateGraphQL(ctx, query, map[string]any{"slug": slug}, 100,
		func(data json.RawMessage) (ghclient.PageInfo, error) {
			var page struct {
				Enterprise *struct {
					Organizations *connection[struct{ Login string }]
				}
			}
			if err := json.Unmarshal(data, &page); err != nil {
				return ghclient.PageInfo{}, errors.New("invalid GitHub enterprise organization response")
			}
			if page.Enterprise == nil || page.Enterprise.Organizations == nil {
				return ghclient.PageInfo{}, errors.New("enterprise is unavailable or inaccessible")
			}
			for _, org := range page.Enterprise.Organizations.Nodes {
				if org.Login == "" {
					return ghclient.PageInfo{}, errors.New("enterprise list contains an organization without a login")
				}
				orgs = append(orgs, strings.ToLower(org.Login))
			}
			return page.Enterprise.Organizations.PageInfo, nil
		})
	if err != nil {
		return nil, err
	}
	slices.Sort(orgs)
	return slices.Compact(orgs), nil
}
