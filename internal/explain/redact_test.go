package explain

import (
	"reflect"
	"strings"
	"testing"
)

// The same cases as ui/src/lib.test.ts "redact", so the server and the UI
// hide the same keys.
func TestRedactKeys(t *testing.T) {
	tests := []struct {
		name string
		in   any
		want any
	}{
		{
			"flat secret keys",
			map[string]any{"api_key": "x", "password": "y", "topic": "z"},
			map[string]any{"api_key": Redacted, "password": Redacted, "topic": "z"},
		},
		{
			"nested and in lists",
			map[string]any{"auth": []any{map[string]any{"accessToken": "t"}}, "n": float64(1)},
			map[string]any{"auth": []any{map[string]any{"accessToken": Redacted}}, "n": float64(1)},
		},
		{
			"case-insensitive",
			map[string]any{"Authorization": "Bearer x", "ClientSecret": "s"},
			map[string]any{"Authorization": Redacted, "ClientSecret": Redacted},
		},
		{
			"objects under secret keys go entirely",
			map[string]any{"credentials": map[string]any{"user": "u", "pass": "p"}},
			map[string]any{"credentials": Redacted},
		},
		{
			"secrets inside string values",
			map[string]any{"note": "use ajs_abcdefgh12345678 here", "list": []any{"sk-abcdefghijklmnopqrstu"}},
			map[string]any{"note": "use " + Redacted + " here", "list": []any{Redacted}},
		},
		{
			"other values unchanged",
			map[string]any{"ok": true, "nil": nil, "num": float64(3), "s": "plain"},
			map[string]any{"ok": true, "nil": nil, "num": float64(3), "s": "plain"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Redact(tc.in); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("Redact = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestRedactDoesNotChangeInput(t *testing.T) {
	in := map[string]any{"token": "t", "inner": map[string]any{"password": "p"}}
	_ = Redact(in)
	if in["token"] != "t" || in["inner"].(map[string]any)["password"] != "p" {
		t.Fatalf("input changed: %v", in)
	}
	if RedactMap(nil) != nil {
		t.Fatal("RedactMap(nil) is not nil")
	}
}

func TestRedactText(t *testing.T) {
	tests := []struct {
		name   string
		in     string
		hidden string // must not appear in the output
		want   string // when set, the exact output
	}{
		{name: "bearer header", in: "Authorization: Bearer abcdefgh.ijk", hidden: "abcdefgh", want: "Authorization: " + Redacted},
		{name: "api token", in: "token ajs_Zx9yW8vU7tS6rQ5p rejected", hidden: "Zx9yW8vU7tS6rQ5p"},
		{name: "webhook secret", in: "secret was ajsw_0123456789abcdef", hidden: "0123456789abcdef"},
		{name: "provider key", in: "key sk-ant-api03-SYNTHETICSYNTHETIC is invalid", hidden: "SYNTHETICSYNTHETIC"},
		{name: "github token", in: "ghp_abcdefghijklmnopqrstuvwx0123", hidden: "abcdefghijklmnopqrst"},
		{name: "aws key", in: "AKIAABCDEFGHIJKLMNOP", hidden: "ABCDEFGHIJKLMNOP"},
		{name: "jwt", in: "eyJhbGciOiJIUzI1.eyJzdWIiOiIxMjM0.SflKxwRJSMeKKF2Q", hidden: "SflKxwRJSMeKKF2Q"},
		{name: "key=value", in: "connect failed password=hunter2 host=db", hidden: "hunter2", want: "connect failed password=" + Redacted + " host=db"},
		{name: "json pair", in: `body {"api_key": "synthetic-key", "q": 1}`, hidden: "synthetic-key"},
		{name: "quoted pair", in: "client_secret='synthetic value'", hidden: "synthetic value"},
		{name: "plain text unchanged", in: "fetch https://example.com failed (HTTP 500)", want: "fetch https://example.com failed (HTTP 500)"},
		{name: "empty", in: "", want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactText(tc.in)
			if tc.hidden != "" && strings.Contains(got, tc.hidden) {
				t.Fatalf("RedactText(%q) = %q still holds %q", tc.in, got, tc.hidden)
			}
			if tc.want != "" && got != tc.want {
				t.Fatalf("RedactText(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if tc.want == "" && tc.in != "" && !strings.Contains(got, Redacted) {
				t.Fatalf("RedactText(%q) = %q, want a redaction", tc.in, got)
			}
		})
	}
}
