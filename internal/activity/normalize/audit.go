package normalize

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/codenote-net/gh-gemba/internal/activity"
)

// Audit normalizes a web audit event and strips credential and personal information fields recursively.
func Audit(raw json.RawMessage, source string) (activity.Activity, error) {
	var event struct {
		ID        string `json:"_document_id"`
		Timestamp *int64 `json:"@timestamp"`
		Action    string
		Actor     string
		Org       string
		Repo      string
	}
	if err := json.Unmarshal(raw, &event); err != nil || event.ID == "" || event.Timestamp == nil || event.Action == "" {
		return activity.Activity{}, errors.New("invalid audit event identity or timestamp")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var data map[string]any
	if err := decoder.Decode(&data); err != nil {
		return activity.Activity{}, errors.New("invalid audit event data")
	}
	scrubAudit(data)
	payload, err := json.Marshal(data)
	if err != nil {
		return activity.Activity{}, err
	}
	return activity.Activity{
		SchemaVersion: 1, ID: "audit:" + event.ID, Type: "audit", OccurredAt: time.UnixMilli(*event.Timestamp).UTC(),
		Actor: event.Actor, Host: "github.com", Org: event.Org, Repo: event.Repo, Data: payload, Sources: []string{source},
	}, nil
}

func scrubAudit(value any) {
	switch value := value.(type) {
	case map[string]any:
		for key, child := range value {
			name := strings.Map(func(r rune) rune {
				if unicode.IsLetter(r) || unicode.IsDigit(r) {
					return unicode.ToLower(r)
				}
				return -1
			}, key)
			if privateAuditField(name) {
				delete(value, key)
			} else {
				scrubAudit(child)
			}
		}
	case []any:
		for _, child := range value {
			scrubAudit(child)
		}
	}
}

func privateAuditField(name string) bool {
	switch name {
	case "externalidentitynameid", "externalidentityusername", "useragent", "requestid", "actorlocation":
		return true
	}
	for _, marker := range []string{"token", "password", "secret", "credential", "authorization", "cookie", "privatekey", "securityheader"} {
		if strings.Contains(name, marker) {
			return true
		}
	}
	return false
}
