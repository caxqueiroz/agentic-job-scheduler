package orchestrator

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/jobspec"
)

// KeyParams are the values an idempotency key template can use.
type KeyParams struct {
	RunID  string
	TaskID string
	// ItemIndex is the fan-out item, or -1 when the task does not fan out.
	ItemIndex int
	// ItemInput is the parameter that receives the fan-out item, if any.
	ItemInput string
	Args      map[string]any
}

// ExpandKey resolves a KEYED task's idempotency key template. It replaces
// {run_id}, {task_id}, {item_index} and {input.<name>}. The attempt number is
// never part of the key, so it is the same on every retry. For a fan-out item
// whose template does not depend on the item, ":<item index>" is appended so
// items never share a key.
func ExpandKey(template string, p KeyParams) (string, error) {
	var b strings.Builder
	itemDependent := false
	rest := template
	for {
		open := strings.IndexByte(rest, '{')
		closeAt := strings.IndexByte(rest, '}')
		if open < 0 {
			if closeAt >= 0 {
				return "", fmt.Errorf("idempotency key %q: unmatched }", template)
			}
			b.WriteString(rest)
			break
		}
		if closeAt >= 0 && closeAt < open {
			return "", fmt.Errorf("idempotency key %q: unmatched }", template)
		}
		end := strings.IndexByte(rest[open:], '}')
		if end < 0 {
			return "", fmt.Errorf("idempotency key %q: unmatched {", template)
		}
		b.WriteString(rest[:open])
		name := rest[open+1 : open+end]
		value, dependsOnItem, err := placeholder(name, p)
		if err != nil {
			return "", fmt.Errorf("idempotency key %q: %w", template, err)
		}
		itemDependent = itemDependent || dependsOnItem
		b.WriteString(value)
		rest = rest[open+end+1:]
	}
	if p.ItemIndex >= 0 && !itemDependent {
		b.WriteString(":" + strconv.Itoa(p.ItemIndex))
	}
	return b.String(), nil
}

func placeholder(name string, p KeyParams) (value string, itemDependent bool, err error) {
	switch {
	case name == "run_id":
		return p.RunID, false, nil
	case name == "task_id":
		return p.TaskID, false, nil
	case name == "item_index":
		if p.ItemIndex < 0 {
			return "", false, nil
		}
		return strconv.Itoa(p.ItemIndex), true, nil
	case strings.HasPrefix(name, "input."):
		arg := strings.TrimPrefix(name, "input.")
		v, ok := p.Args[arg]
		if !ok {
			return "", false, fmt.Errorf("input %q is not an argument of the task", arg)
		}
		s, err := renderKeyValue(v)
		return s, p.ItemIndex >= 0 && arg == p.ItemInput, err
	default:
		return "", false, fmt.Errorf("unknown placeholder {%s}", name)
	}
}

// renderKeyValue writes strings as they are and other JSON values in their
// canonical (RFC 8785) form.
func renderKeyValue(v any) (string, error) {
	if s, ok := v.(string); ok {
		return s, nil
	}
	data, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("render input: %w", err)
	}
	canonical, err := jobspec.Canonicalize(data)
	if err != nil {
		return "", fmt.Errorf("render input: %w", err)
	}
	return string(canonical), nil
}
