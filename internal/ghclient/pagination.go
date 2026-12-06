package ghclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
)

// PaginateREST follows rel="next" links, passing each page and its headers to visit.
func (c *Client) PaginateREST(ctx context.Context, path string, visit func(json.RawMessage, http.Header) error) error {
	if visit == nil {
		return errors.New("REST pagination requires a callback")
	}
	endpoint, err := c.resolve(c.base, path)
	if err != nil {
		return err
	}
	seen := make(map[string]bool)
	for {
		current := endpoint.String()
		if seen[current] {
			return errors.New("GitHub REST pagination did not advance")
		}
		seen[current] = true
		var page json.RawMessage
		response, err := c.get(ctx, endpoint, &page)
		if err != nil {
			return err
		}
		if err := visit(page, response.header); err != nil {
			return err
		}
		next, ok := nextLink(response.header.Values("Link"))
		if !ok {
			return nil
		}
		endpoint, err = c.resolve(response.endpoint, next)
		if err != nil {
			return err
		}
	}
}

func nextLink(values []string) (string, bool) {
	for _, value := range values {
		for _, link := range splitLink(value, ',') {
			target, attributes, ok := strings.Cut(strings.TrimSpace(link), ">")
			if !ok || !strings.HasPrefix(target, "<") {
				continue
			}
			for _, attribute := range splitLink(attributes, ';') {
				name, val, ok := strings.Cut(strings.TrimSpace(attribute), "=")
				if ok && strings.EqualFold(strings.TrimSpace(name), "rel") &&
					slices.Contains(strings.Fields(strings.Trim(strings.TrimSpace(val), `"`)), "next") {
					return target[1:], true
				}
			}
		}
	}
	return "", false
}

// Link targets and quoted attributes can contain delimiters.
func splitLink(value string, delimiter rune) []string {
	parts := make([]string, 0, 2)
	start := 0
	inTarget, quoted, escaped := false, false, false
	for i, char := range value {
		switch {
		case escaped:
			escaped = false
		case quoted:
			switch char {
			case '"':
				quoted = false
			case '\\':
				escaped = true
			}
		case inTarget:
			inTarget = char != '>'
		case char == '<':
			inTarget = true
		case char == '"':
			quoted = true
		case char == delimiter:
			parts = append(parts, value[start:i])
			start = i + 1
		}
	}
	return append(parts, value[start:])
}
