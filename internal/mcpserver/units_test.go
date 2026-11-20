package mcpserver

import (
	"errors"
	"fmt"
	"testing"

	"connectrpc.com/connect"
)

func TestFromAPI(t *testing.T) {
	for _, tc := range []struct {
		in   error
		want Code
	}{
		{connect.NewError(connect.CodeInvalidArgument, errors.New("inputs: missing topic")), CodeInvalidArgument},
		{connect.NewError(connect.CodeNotFound, errors.New("run not found")), CodeNotFound},
		{connect.NewError(connect.CodePermissionDenied, errors.New(`token lacks scope "run"`)), CodePermissionDenied},
		{connect.NewError(connect.CodeUnauthenticated, errors.New("a valid API token is required")), CodeUnauthenticated},
		{connect.NewError(connect.CodeFailedPrecondition, errors.New("run is finished")), CodeFailedPrecondition},
		{connect.NewError(connect.CodeUnavailable, errors.New("down")), CodeUnavailable},
		{connect.NewError(connect.CodeInternal, errors.New("start run failed")), CodeInternal},
		{fmt.Errorf("dial: %w", errors.New("connection refused")), CodeUnavailable},
		{&ToolError{Code: CodeNotAvailable, Message: "x"}, CodeNotAvailable},
	} {
		var te *ToolError
		if !errors.As(fromAPI("op", tc.in), &te) || te.Code != tc.want {
			t.Errorf("fromAPI(%v) = %v, want code %s", tc.in, te, tc.want)
		}
	}
	// Transport errors never leak details such as addresses.
	if got := fromAPI("op", errors.New("dial tcp 10.0.0.1:8080")).Error(); got != "unavailable: op: the scheduler API could not be reached" {
		t.Errorf("transport error text = %q", got)
	}
}

func TestParseToolError(t *testing.T) {
	for _, tc := range []struct {
		text string
		ok   bool
		code Code
	}{
		{"not_available: approve is not available yet", true, CodeNotAvailable},
		{"invalid_argument: validating \"arguments\": x", true, CodeInvalidArgument},
		{"something else: x", false, ""},
		{"no colon", false, ""},
	} {
		te, ok := ParseToolError(tc.text)
		if ok != tc.ok || (ok && te.Code != tc.code) {
			t.Errorf("ParseToolError(%q) = %v, %v", tc.text, te, ok)
		}
	}
	err := notAvailable(ToolApprove, "approval steps (AJS-07)")
	if !errors.Is(err, ErrNotAvailable) || errors.Is(err, &ToolError{Code: CodeNotFound}) {
		t.Errorf("errors.Is on %v", err)
	}
	te, ok := ParseToolError(err.Error())
	if !ok || te.Code != CodeNotAvailable {
		t.Errorf("round trip of %q failed", err)
	}
}

func TestCutResource(t *testing.T) {
	for _, tc := range []struct {
		uri, want string
		ok        bool
	}{
		{"ajs://jobs/digest", "digest", true},
		{"ajs://jobs/daily%20digest", "daily digest", true},
		{"ajs://jobs/", "", false},
		{"ajs://jobs/a/b", "", false},
		{"ajs://runs/x", "", false},
	} {
		got, ok := cutResource(tc.uri, "ajs://jobs/")
		if got != tc.want || ok != tc.ok {
			t.Errorf("cutResource(%q) = %q, %v", tc.uri, got, ok)
		}
	}
}
