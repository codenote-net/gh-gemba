package ghclient

import (
	"errors"
	"net/http"
	"testing"
)

func TestSSOResponseMetadata(t *testing.T) {
	const authorize = "https://github.com/orgs/acme/sso?authorization_request=example"
	client, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/acme/private" {
			w.Header().Set("X-GitHub-SSO", "required; url="+authorize)
			jsonReply(w, http.StatusForbidden, "{}")
			return
		}
		w.Header().Set("X-GitHub-SSO", "partial-results; organizations=101,102")
		jsonReply(w, http.StatusOK, "[]")
	}, nil)
	_, err := client.REST(t.Context(), "/repos/acme/private", nil)
	var skip *SkipError
	if !errors.As(err, &skip) || !skip.RequiresSSO || skip.AuthorizationURL != authorize {
		t.Fatalf("SSO error = %+v", skip)
	}
	_, err = client.REST(t.Context(), "/search/issues", nil)
	must(t, err)
	stats := client.Stats()
	if stats.PartialSSO != 1 || stats.RequestsByBucket["search"] != 1 || stats.RequestsByBucket["core"] != 1 {
		t.Fatalf("stats = %+v", stats)
	}
	if got := ssoURL("required; url=https://github.com/orgs/acme/sso?access_token=example"); got != "" {
		t.Fatal("authorization URL retained a token parameter")
	}
}
