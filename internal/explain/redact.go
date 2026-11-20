package explain

import (
	"regexp"
)

// Redacted replaces a secret value.
const Redacted = "[redacted]"

// secretKey matches keys whose values are never shown. It is the rule of
// the UI's redact.ts, so the server and the UI hide the same fields.
var secretKey = regexp.MustCompile(`(?i)secret|token|passw(or)?d|api[-_]?key|authorization|credential|private[-_]?key|cookie|session`)

// secretText matches secrets inside free text (errors, log lines, string
// values): well-known token shapes, and the value of a "key=value" or
// "key: value" pair whose key looks secret.
var secretText = []*regexp.Regexp{
	// "Bearer <token>" (Authorization headers).
	regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]{8,}`),
	// This service's API tokens and webhook secrets.
	regexp.MustCompile(`\bajsw?_[A-Za-z0-9_-]{8,}`),
	// Common provider key shapes: sk-..., GitHub, AWS access keys, Slack.
	regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}`),
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`),
	// JSON Web Tokens.
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`),
}

// secretPair matches key=value, key: value and "key": "value" where the key
// looks secret; the value (group 3) is replaced.
var secretPair = regexp.MustCompile(
	`(?i)\b([A-Za-z0-9_-]*(?:secret|token|passw(?:or)?d|api[-_]?key|authorization|credential|private[-_]?key|cookie|session)[A-Za-z0-9_-]*)("?\s*[:=]\s*)("[^"]*"|'[^']*'|[^\s,;&"'}]+)`)

// IsSecretKey reports whether values under key are never shown.
func IsSecretKey(key string) bool { return secretKey.MatchString(key) }

// RedactText hides secrets inside free text.
func RedactText(s string) string {
	if s == "" {
		return s
	}
	// Token shapes first: "Authorization: Bearer x" must lose the whole
	// token, not just the word Bearer.
	for _, re := range secretText {
		s = re.ReplaceAllString(s, Redacted)
	}
	return secretPair.ReplaceAllString(s, "${1}${2}"+Redacted)
}

// Redact returns a copy of a decoded JSON value with the values of
// secret-looking keys, at any depth, replaced by Redacted, and secrets
// inside strings hidden by RedactText.
func Redact(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			if IsSecretKey(k) {
				out[k] = Redacted
				continue
			}
			out[k] = Redact(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = Redact(val)
		}
		return out
	case string:
		return RedactText(t)
	default:
		return v
	}
}

// RedactMap is Redact for a JSON object. A nil map stays nil.
func RedactMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out, _ := Redact(m).(map[string]any)
	return out
}
