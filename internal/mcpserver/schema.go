package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var uuidRE = regexp.MustCompile(uuidPattern)

// rule tightens the input schema inferred from a tool's input type. The SDK
// validates every call against the final schema before the handler runs,
// and tools/list shows it, so models see the same limits that are enforced.
type rule func(*jsonschema.Schema) error

func prop(s *jsonschema.Schema, name string) (*jsonschema.Schema, error) {
	p, ok := s.Properties[name]
	if !ok {
		return nil, fmt.Errorf("schema has no property %q", name)
	}
	return p, nil
}

func setRequired(s *jsonschema.Schema, name string, required bool) {
	out := s.Required[:0:0]
	for _, r := range s.Required {
		if r != name {
			out = append(out, r)
		}
	}
	if required {
		out = append(out, name)
	}
	s.Required = out
}

func edit(name string, required bool, f func(p *jsonschema.Schema)) rule {
	return func(s *jsonschema.Schema) error {
		p, err := prop(s, name)
		if err != nil {
			return err
		}
		f(p)
		setRequired(s, name, required)
		return nil
	}
}

func uuidRule(name string) rule {
	return edit(name, true, func(p *jsonschema.Schema) {
		p.Pattern = uuidPattern
		p.Format = "uuid"
	})
}

func jobNameRule(name string, required bool) rule {
	return edit(name, required, func(p *jsonschema.Schema) {
		p.MinLength = ptr(1)
		p.MaxLength = ptr(maxJobNameLen)
		p.Pattern = jobNamePattern
	})
}

func eventNameRule(name string) rule {
	return edit(name, true, func(p *jsonschema.Schema) {
		p.MinLength = ptr(1)
		p.MaxLength = ptr(63)
		p.Pattern = eventNamePattern
	})
}

func taskIDRule(name string) rule {
	return edit(name, true, func(p *jsonschema.Schema) {
		p.MinLength = ptr(1)
		p.MaxLength = ptr(maxTaskIDLen)
		p.Pattern = jobNamePattern
	})
}

// optionalTaskIDRule is taskIDRule for a field that may be omitted; when
// present it must not be empty.
func optionalTaskIDRule(name string) rule {
	return edit(name, false, func(p *jsonschema.Schema) {
		p.MinLength = ptr(1)
		p.MaxLength = ptr(maxTaskIDLen)
		p.Pattern = jobNamePattern
	})
}

func lenRule(name string, minLen, maxLen int) rule {
	return edit(name, minLen > 0, func(p *jsonschema.Schema) {
		p.MinLength = ptr(minLen)
		p.MaxLength = ptr(maxLen)
	})
}

func maxLenRule(name string, maxLen int) rule {
	return edit(name, false, func(p *jsonschema.Schema) { p.MaxLength = ptr(maxLen) })
}

func rangeRule(name string, lo, hi float64) rule {
	return edit(name, false, func(p *jsonschema.Schema) {
		p.Minimum = ptr(lo)
		p.Maximum = ptr(hi)
	})
}

func minRule(name string, lo float64) rule {
	return edit(name, false, func(p *jsonschema.Schema) { p.Minimum = ptr(lo) })
}

func pageSizeRule(name string) rule { return rangeRule(name, 1, maxPageSize) }

func dateTimeRule(name string) rule {
	return edit(name, false, func(p *jsonschema.Schema) { p.Format = "date-time" })
}

func statusesRule(name string) rule {
	return edit(name, false, func(p *jsonschema.Schema) {
		p.Types, p.Type = nil, "array"
		p.Items = &jsonschema.Schema{Type: "string", Enum: runStatusNames()}
		p.UniqueItems = true
	})
}

// handler is a tool's logic: typed input in, typed output or error out.
type handler[In, Out any] func(ctx context.Context, in In) (Out, error)

// add registers a tool whose input schema is inferred from In and then
// tightened by rules. Each call gets the caller's token, and its outcome is
// logged without inputs, which may hold secrets.
func add[In, Out any](s *Server, t *mcp.Tool, h handler[In, Out], rules ...rule) error {
	schema, err := jsonschema.For[In](nil)
	if err != nil {
		return fmt.Errorf("tool %s: infer input schema: %w", t.Name, err)
	}
	for _, r := range rules {
		if err := r(schema); err != nil {
			return fmt.Errorf("tool %s: %w", t.Name, err)
		}
	}
	schema.AdditionalProperties = &jsonschema.Schema{Not: &jsonschema.Schema{}}
	t.InputSchema = schema
	name := t.Name
	mcp.AddTool(s.mcp, t, func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		start := time.Now()
		var zero Out
		ctx, err := s.callContext(ctx, req.Extra)
		if err != nil {
			return nil, zero, err
		}
		out, err := h(ctx, in)
		code := "ok"
		if err != nil {
			code = string(CodeInternal)
			var te *ToolError
			if errors.As(err, &te) {
				code = string(te.Code)
			}
		}
		s.logger.InfoContext(ctx, "tool call", "tool", name, "result", code, "duration_ms", time.Since(start).Milliseconds())
		if err != nil {
			return nil, zero, err
		}
		return nil, out, nil
	})
	return nil
}
