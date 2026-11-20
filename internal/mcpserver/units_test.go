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
	err := &ToolError{Code: CodeNotAvailable, Message: "approve is not available"}
	if !errors.Is(err, ErrNotAvailable) || errors.Is(err, &ToolError{Code: CodeNotFound}) {
		t.Errorf("errors.Is on %v", err)
	}
	te, ok := ParseToolError(err.Error())
	if !ok || te.Code != CodeNotAvailable {
		t.Errorf("round trip of %q failed", err)
	}
}

func TestSplitTaskRowID(t *testing.T) {
	for _, tc := range []struct {
		in, task string
		item     int32 // -1: none
	}{
		{"fetch", "fetch", -1},
		{"fetch[2]", "fetch", 2},
		{"fetch[0]", "fetch", 0},
		{"a[1][3]", "a[1]", 3},
		{"fetch[]", "fetch[]", -1},
		{"fetch[01]", "fetch[01]", -1},
		{"fetch[-1]", "fetch[-1]", -1},
		{"[4]", "[4]", -1},
	} {
		task, item := splitTaskRowID(tc.in)
		got := int32(-1)
		if item != nil {
			got = *item
		}
		if task != tc.task || got != tc.item {
			t.Errorf("splitTaskRowID(%q) = %q, %d; want %q, %d", tc.in, task, got, tc.task, tc.item)
		}
	}
}

func TestLogCursor(t *testing.T) {
	c := logCursor{Attempt: 3, APIToken: "abc"}
	got, err := decodeLogCursor(c.encode())
	if err != nil || got != c {
		t.Fatalf("round trip = %+v, %v", got, err)
	}
	for _, bad := range []string{"!!", "e30", logCursor{Attempt: 0, APIToken: "x"}.encode(), logCursor{Attempt: 1}.encode()} {
		if _, err := decodeLogCursor(bad); !errors.Is(err, &ToolError{Code: CodeInvalidArgument}) {
			t.Errorf("decodeLogCursor(%q) = %v, want invalid_argument", bad, err)
		}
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
