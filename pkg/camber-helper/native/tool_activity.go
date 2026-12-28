package native

import (
	"encoding/json"
	"strings"
	"unicode"
	"unicode/utf8"
)

const toolActivityKey = "camber/toolActivity"
const codexActivityTool = "update_running_summary"

// A provider can name a run before it starts (Codex) or retrospectively
// identify the calls it covered (Claude). IDs are scoped to a turn.
type toolActivity struct {
	ID      string `json:"id"`
	Summary string `json:"summary,omitempty"`
	Past    string `json:"past"`
}

func codexActivitySpec() codexObject {
	label := codexObject{"type": "string", "minLength": 1, "maxLength": 50}
	return codexObject{
		"type":         "function",
		"name":         codexActivityTool,
		"deferLoading": false,
		"description":  "Call immediately before the first tool in each new multi-call objective to title the group in the user's language. Provide a short active heading (summary, e.g. Checking auth tests) and its completed form (past, e.g. Checked auth tests). Use single lines of at most 50 characters. Skip single actions and direct answers. Repeat only for a new objective.",
		"inputSchema": codexObject{
			"type":                 "object",
			"properties":           codexObject{"summary": label, "past": label},
			"required":             []string{"summary", "past"},
			"additionalProperties": false,
		},
	}
}

func codexActivity(id string, args json.RawMessage) *toolActivity {
	var labels struct{ Summary, Past string }
	if id == "" || json.Unmarshal(args, &labels) != nil {
		return nil
	}
	summary, past := activityLabel(labels.Summary, 50), activityLabel(labels.Past, 50)
	if summary == "" || past == "" {
		return nil
	}
	return &toolActivity{ID: id, Summary: summary, Past: past}
}

func activityLabel(value string, limit int) string {
	value = strings.TrimSpace(value)
	if utf8.RuneCountInString(value) > limit || strings.ContainsAny(value, "\u2028\u2029") || strings.IndexFunc(value, unicode.IsControl) >= 0 {
		return ""
	}
	return value
}
