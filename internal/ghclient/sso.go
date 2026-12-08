package ghclient

import (
	"net/url"
	"strings"
)

func partialSSO(header string) bool {
	directive, _, _ := strings.Cut(header, ";")
	return strings.EqualFold(strings.TrimSpace(directive), "partial-results")
}

func ssoURL(header string) string {
	for part := range strings.SplitSeq(header, ";") {
		key, raw, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(key), "url") {
			continue
		}
		u, err := url.Parse(strings.TrimSpace(raw))
		if err == nil && u.Scheme == "https" && strings.EqualFold(u.Host, "github.com") &&
			u.User == nil && u.Fragment == "" {
			query, err := url.ParseQuery(u.RawQuery)
			if err != nil {
				return ""
			}
			for name := range query {
				switch strings.ToLower(name) {
				case "token", "access_token", "authorization", "password", "client_secret":
					return ""
				}
			}
			return u.String()
		}
	}
	return ""
}
