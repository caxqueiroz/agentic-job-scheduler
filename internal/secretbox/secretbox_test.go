package secretbox_test

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/secretbox"
)

func testBox(t *testing.T) *secretbox.Box {
	t.Helper()
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	b, err := secretbox.ParseKey(key)
	if err != nil {
		t.Fatalf("ParseKey: %v", err)
	}
	return b
}

func TestSealOpenRoundTrip(t *testing.T) {
	b := testBox(t)
	for _, pt := range [][]byte{[]byte("https://hooks.slack.com/services/T0000/B0000/XXXXXXXX"), {}} {
		got, err := b.Open(b.Seal(pt, []byte("ns-1")), []byte("ns-1"))
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		if !bytes.Equal(got, pt) {
			t.Fatalf("round trip = %q, want %q", got, pt)
		}
	}
}

func TestOpenWrongAADFails(t *testing.T) {
	b := testBox(t)
	if _, err := b.Open(b.Seal([]byte("x"), []byte("ns-1")), []byte("ns-2")); err == nil {
		t.Fatal("Open with a different AAD succeeded")
	}
}

func TestOpenTamperedFails(t *testing.T) {
	b := testBox(t)
	sealed := b.Seal([]byte("secret"), []byte("ns"))
	tests := map[string][]byte{
		"flipped last byte":  append(append([]byte{}, sealed[:len(sealed)-1]...), sealed[len(sealed)-1]^1),
		"flipped nonce byte": append([]byte{sealed[0] ^ 1}, sealed[1:]...),
		"truncated":          sealed[:5],
		"empty":              nil,
	}
	for name, in := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := b.Open(in, []byte("ns")); err == nil {
				t.Fatal("Open of tampered input succeeded")
			}
		})
	}
}

func TestSealUsesFreshNonce(t *testing.T) {
	b := testBox(t)
	a, c := b.Seal([]byte("same"), []byte("ns")), b.Seal([]byte("same"), []byte("ns"))
	if bytes.Equal(a, c) {
		t.Fatal("two seals of the same plaintext are identical")
	}
	if bytes.Equal(a[:12], c[:12]) {
		t.Fatal("nonces repeat")
	}
}

func TestParseKeyAccepts(t *testing.T) {
	raw := bytes.Repeat([]byte{1}, 32)
	for name, s := range map[string]string{
		"std": base64.StdEncoding.EncodeToString(raw),
		"raw": base64.RawStdEncoding.EncodeToString(raw),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := secretbox.ParseKey(s); err != nil {
				t.Fatalf("ParseKey: %v", err)
			}
		})
	}
}

func TestParseKeyRejects(t *testing.T) {
	tests := map[string]string{
		"empty":      "",
		"not base64": "not*base64*at*all!!",
		"16 bytes":   base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{9}, 16)),
		"33 bytes":   base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{9}, 33)),
	}
	for name, in := range tests {
		t.Run(name, func(t *testing.T) {
			b, err := secretbox.ParseKey(in)
			if err == nil || b != nil {
				t.Fatalf("ParseKey(%q) = %v, %v; want error", in, b, err)
			}
			if in != "" && strings.Contains(err.Error(), in) {
				t.Fatalf("error %q echoes the input", err)
			}
		})
	}
}
