package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Code is a stable, machine-readable tool error code. Every tool error's
// text starts with "<code>: ", so a model or a client can branch on it.
type Code string

// Tool error codes.
const (
	CodeInvalidArgument    Code = "invalid_argument"
	CodeNotFound           Code = "not_found"
	CodePermissionDenied   Code = "permission_denied"
	CodeUnauthenticated    Code = "unauthenticated"
	CodeFailedPrecondition Code = "failed_precondition"
	CodeAlreadyExists      Code = "already_exists"
	CodeUnavailable        Code = "unavailable"
	// CodeNotAvailable: the tool exists but the API it needs does not yet.
	// Retrying will not help until the server is upgraded.
	CodeNotAvailable Code = "not_available"
	CodeInternal     Code = "internal"
)

// ToolError is the error every tool returns. Its text is "<code>: <message>".
type ToolError struct {
	Code    Code
	Message string
}

func (e *ToolError) Error() string { return string(e.Code) + ": " + e.Message }

// Is matches another *ToolError with the same code, so
// errors.Is(err, ErrNotAvailable) works.
func (e *ToolError) Is(target error) bool {
	var t *ToolError
	return errors.As(target, &t) && t.Code == e.Code
}

// ErrNotAvailable matches every not_available tool error.
var ErrNotAvailable = &ToolError{Code: CodeNotAvailable}

// ParseToolError reads the code back from a tool error text. ok is false
// when the text does not start with a known code.
func ParseToolError(text string) (e *ToolError, ok bool) {
	code, msg, found := strings.Cut(text, ": ")
	if !found {
		return nil, false
	}
	switch c := Code(code); c {
	case CodeInvalidArgument, CodeNotFound, CodePermissionDenied, CodeUnauthenticated,
		CodeFailedPrecondition, CodeAlreadyExists, CodeUnavailable, CodeNotAvailable, CodeInternal:
		return &ToolError{Code: c, Message: msg}, true
	}
	return nil, false
}

// codeSchemaErrors gives the tool errors the SDK writes itself (input that
// fails the schema, or cannot be decoded) the invalid_argument code, so that
// every tool error starts with a code.
func codeSchemaErrors(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		res, err := next(ctx, method, req)
		ctr, ok := res.(*mcp.CallToolResult)
		if err != nil || method != "tools/call" || !ok || !ctr.IsError {
			return res, err
		}
		for _, c := range ctr.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				if _, coded := ParseToolError(tc.Text); !coded {
					tc.Text = string(CodeInvalidArgument) + ": " + tc.Text
				}
			}
		}
		return res, nil
	}
}

func invalidArgument(format string, args ...any) error {
	return &ToolError{Code: CodeInvalidArgument, Message: fmt.Sprintf(format, args...)}
}

// notAvailable reports a tool whose API is not in this version of the
// scheduler.
func notAvailable(tool, needs string) error {
	return &ToolError{
		Code:    CodeNotAvailable,
		Message: fmt.Sprintf("%s is not available yet: the scheduler API has no %s. The input was valid; do not retry until the server is upgraded", tool, needs),
	}
}

// fromAPI turns an API error into a tool error. The API's messages are
// written for clients and never hold secrets, so they are passed on.
func fromAPI(what string, err error) error {
	var te *ToolError
	if errors.As(err, &te) {
		return te
	}
	var ce *connect.Error
	if !errors.As(err, &ce) {
		return &ToolError{Code: CodeUnavailable, Message: what + ": the scheduler API could not be reached"}
	}
	code := CodeInternal
	switch ce.Code() {
	case connect.CodeInvalidArgument, connect.CodeOutOfRange:
		code = CodeInvalidArgument
	case connect.CodeNotFound:
		code = CodeNotFound
	case connect.CodePermissionDenied:
		code = CodePermissionDenied
	case connect.CodeUnauthenticated:
		code = CodeUnauthenticated
	case connect.CodeFailedPrecondition:
		code = CodeFailedPrecondition
	case connect.CodeAlreadyExists:
		code = CodeAlreadyExists
	case connect.CodeUnavailable, connect.CodeDeadlineExceeded, connect.CodeResourceExhausted, connect.CodeAborted:
		code = CodeUnavailable
	}
	msg := ce.Message()
	if msg == "" {
		msg = ce.Code().String()
	}
	return &ToolError{Code: code, Message: what + ": " + msg}
}
