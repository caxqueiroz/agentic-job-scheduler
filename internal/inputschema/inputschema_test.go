package inputschema

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

const personSchema = `{
  "input_schema": {
    "$schema": "https://json-schema.org/draft/2020-12/schema",
    "type": "object",
    "properties": {
      "topic": {"type": "string", "pattern": "^[a-z]+$"},
      "limit": {"$ref": "#/$defs/limit"}
    },
    "required": ["topic"],
    "additionalProperties": false,
    "$defs": {"limit": {"type": "integer", "minimum": 1}}
  }
}`

func TestValidate(t *testing.T) {
	s, err := FromSpec([]byte(personSchema))
	if err != nil {
		t.Fatalf("FromSpec: %v", err)
	}
	tests := []struct {
		name      string
		inputs    string
		ok        bool
		wantParts []string
		forbidden string
	}{
		{name: "valid", inputs: `{"topic":"llamas","limit":3}`, ok: true},
		{name: "missing required", inputs: `{}`, wantParts: []string{`"required"`, "topic"}},
		{name: "wrong type", inputs: `{"topic":12}`, wantParts: []string{"/topic", "got number"}},
		{name: "local ref", inputs: `{"topic":"a","limit":0}`, wantParts: []string{"/limit", `"minimum"`}},
		{name: "pattern does not echo value", inputs: `{"topic":"SECRET-VALUE-123"}`, wantParts: []string{"/topic", `"pattern"`}, forbidden: "SECRET-VALUE-123"},
		{name: "extra property not echoed", inputs: `{"topic":"a","hunter2":1}`, wantParts: []string{"1 unexpected"}, forbidden: "hunter2"},
		{name: "not an object", inputs: `[1,2]`, wantParts: []string{"JSON object"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := s.Validate([]byte(tt.inputs))
			if tt.ok {
				if err != nil {
					t.Fatalf("Validate: %v", err)
				}
				return
			}
			var ve *ValidationError
			if !errors.As(err, &ve) {
				t.Fatalf("err = %v, want *ValidationError", err)
			}
			for _, p := range tt.wantParts {
				if !strings.Contains(err.Error(), p) {
					t.Errorf("error %q lacks %q", err, p)
				}
			}
			if tt.forbidden != "" && strings.Contains(err.Error(), tt.forbidden) {
				t.Errorf("error %q echoes the input value", err)
			}
		})
	}
}

func TestNoSchemaAcceptsObjects(t *testing.T) {
	s, err := FromSpec([]byte(`{"tasks":[]}`))
	if err != nil {
		t.Fatalf("FromSpec: %v", err)
	}
	if s != nil {
		t.Fatal("schema should be nil without input_schema")
	}
	if err := s.Validate([]byte(`{"anything":true}`)); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if err := s.Validate([]byte(`"text"`)); err == nil {
		t.Fatal("non-object inputs accepted")
	}
}

// TestNoNetworkOrFileAccess proves that no schema can make the compiler or
// validator fetch a URL or read a file.
func TestNoNetworkOrFileAccess(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"type":"string"}`))
	}))
	t.Cleanup(srv.Close)

	file := filepath.Join(t.TempDir(), "s.json")
	if err := os.WriteFile(file, []byte(`{"type":"string"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	specs := map[string]string{
		"http ref":             `{"input_schema":{"$ref":"` + srv.URL + `/s.json"}}`,
		"nested http ref":      `{"input_schema":{"properties":{"a":{"$ref":"` + srv.URL + `/s.json"}}}}`,
		"file ref":             `{"input_schema":{"$ref":"file://` + file + `"}}`,
		"relative ref":         `{"input_schema":{"$ref":"s.json"}}`,
		"dynamic ref":          `{"input_schema":{"$dynamicRef":"` + srv.URL + `/s.json"}}`,
		"remote meta-schema":   `{"input_schema":{"$schema":"` + srv.URL + `/meta"}}`,
		"id with relative ref": `{"input_schema":{"$id":"` + srv.URL + `/base/","properties":{"a":{"$ref":"s.json"}}}}`,
		"ref in array item":    `{"input_schema":{"allOf":[{"$ref":"` + srv.URL + `/s.json"}]}}`,
	}
	for name, spec := range specs {
		t.Run(name, func(t *testing.T) {
			if _, err := FromSpec([]byte(spec)); err == nil {
				t.Fatal("FromSpec accepted a schema with an external reference")
			}
		})
	}

	// The loader itself refuses every URL, even if the pre-check were bypassed.
	// (The library does not wrap loader errors, so match the message.)
	if _, err := compileBypassingCheck(`{"$ref":"` + srv.URL + `/s.json"}`); err == nil || !strings.Contains(err.Error(), ErrLoadRefused.Error()) {
		t.Fatalf("loader err = %v, want ErrLoadRefused", err)
	}
	if _, err := compileBypassingCheck(`{"$ref":"file://` + file + `"}`); err == nil || !strings.Contains(err.Error(), ErrLoadRefused.Error()) {
		t.Fatalf("file loader err = %v, want ErrLoadRefused", err)
	}

	// A local-only schema with an $id pointing at the server compiles and
	// validates without touching it.
	s, err := FromSpec([]byte(`{"input_schema":{"$id":"` + srv.URL + `/x","type":"object","properties":{"a":{"$ref":"#/$defs/a"}},"$defs":{"a":{"type":"string"}}}}`))
	if err != nil {
		t.Fatalf("FromSpec local: %v", err)
	}
	if err := s.Validate([]byte(`{"a":"b"}`)); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("server received %d requests, want 0", n)
	}
}

// TestDataIsNotMistakenForSchemas: property names that look like keywords
// and $ref-like values in default, examples, const and enum are data, not
// references, and must not be rejected or fetched.
func TestDataIsNotMistakenForSchemas(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"type":"string"}`))
	}))
	t.Cleanup(srv.Close)
	remote := srv.URL + "/s.json"

	spec := `{"input_schema":{
	  "type":"object",
	  "properties":{
	    "$ref":{"type":"string"},
	    "$schema":{"type":"string"},
	    "properties":{"type":"object"},
	    "doc":{"type":"object",
	      "default":{"$ref":"` + remote + `"},
	      "examples":[{"$ref":"` + remote + `"},{"$schema":"` + remote + `"}]},
	    "pinned":{"const":{"$ref":"` + remote + `"}},
	    "choice":{"enum":[{"$ref":"` + remote + `"},"plain"]}
	  },
	  "required":["$ref"],
	  "patternProperties":{"^\\$":{"type":"string"}}
	}}`
	s, err := FromSpec([]byte(spec))
	if err != nil {
		t.Fatalf("FromSpec rejected a valid schema: %v", err)
	}
	if err := s.Validate([]byte(`{"$ref":"just a value","$schema":"also a value","pinned":{"$ref":"` + remote + `"},"choice":"plain"}`)); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if err := s.Validate([]byte(`{"$ref":1}`)); err == nil {
		t.Fatal("a wrong type for the property named $ref was accepted")
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("server received %d requests, want 0", n)
	}
}

// TestExternalRefsInEverySchemaKeyword: a remote reference is rejected
// wherever a subschema can appear.
func TestExternalRefsInEverySchemaKeyword(t *testing.T) {
	ref := `{"$ref":"https://example.invalid/s.json"}`
	for name, schema := range map[string]string{
		"properties":            `{"properties":{"a":` + ref + `}}`,
		"patternProperties":     `{"patternProperties":{"^a":` + ref + `}}`,
		"additionalProperties":  `{"additionalProperties":` + ref + `}`,
		"items (schema)":        `{"items":` + ref + `}`,
		"items (array)":         `{"$schema":"http://json-schema.org/draft-07/schema#","items":[{"type":"string"},` + ref + `]}`,
		"prefixItems":           `{"prefixItems":[` + ref + `]}`,
		"allOf":                 `{"allOf":[` + ref + `]}`,
		"anyOf":                 `{"anyOf":[` + ref + `]}`,
		"oneOf":                 `{"oneOf":[` + ref + `]}`,
		"not":                   `{"not":` + ref + `}`,
		"if/then/else":          `{"if":{"type":"object"},"then":{"type":"object"},"else":` + ref + `}`,
		"contains":              `{"contains":` + ref + `}`,
		"propertyNames":         `{"propertyNames":` + ref + `}`,
		"dependentSchemas":      `{"dependentSchemas":{"a":` + ref + `}}`,
		"dependencies":          `{"$schema":"http://json-schema.org/draft-07/schema#","dependencies":{"a":` + ref + `,"b":["c"]}}`,
		"$defs":                 `{"$defs":{"x":` + ref + `}}`,
		"definitions":           `{"definitions":{"x":` + ref + `}}`,
		"unevaluatedProperties": `{"unevaluatedProperties":` + ref + `}`,
		"nested deep":           `{"properties":{"a":{"items":{"allOf":[{"not":` + ref + `}]}}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := FromSpec([]byte(`{"input_schema":` + schema + `}`))
			if err == nil || !strings.Contains(err.Error(), "only local references") {
				t.Fatalf("err = %v, want a local-references error", err)
			}
		})
	}
}

func TestInvalidSchemas(t *testing.T) {
	for name, spec := range map[string]string{
		"not json":          `{`,
		"spec not object":   `[]`,
		"schema not object": `{"input_schema":"string"}`,
		"bad keyword type":  `{"input_schema":{"type":12}}`,
		"bad regex":         `{"input_schema":{"pattern":"("}}`,
		"missing local def": `{"input_schema":{"$ref":"#/$defs/nope"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := FromSpec([]byte(spec)); err == nil {
				t.Fatal("FromSpec accepted an invalid schema")
			}
		})
	}
}

// TestSpecKeys checks that the input schema is found under its JSON name
// (as `ajs spec` writes it) and its proto name, and that a spec with both is
// refused rather than one of them silently ignored.
func TestSpecKeys(t *testing.T) {
	const schema = `{"type":"object","required":["topic"]}`
	cases := []struct {
		name     string
		spec     string
		wantErr  bool
		noSchema bool
	}{
		{name: "json name", spec: `{"inputSchema":` + schema + `}`},
		{name: "proto name", spec: `{"input_schema":` + schema + `}`},
		{name: "both", spec: `{"inputSchema":` + schema + `,"input_schema":` + schema + `}`, wantErr: true},
		{name: "null", spec: `{"inputSchema":null}`, noSchema: true},
		{name: "neither", spec: `{"tasks":[]}`, noSchema: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, err := FromSpec([]byte(tc.spec))
			if tc.wantErr {
				if err == nil {
					t.Fatal("FromSpec accepted a spec with both keys")
				}
				return
			}
			if err != nil {
				t.Fatalf("FromSpec: %v", err)
			}
			if tc.noSchema {
				if s != nil {
					t.Fatal("schema should be nil")
				}
				return
			}
			if err := s.Validate([]byte(`{"sources":[]}`)); err == nil {
				t.Fatal("inputs without the required topic were accepted")
			}
			if err := s.Validate([]byte(`{"topic":"synthetic"}`)); err != nil {
				t.Fatalf("Validate: %v", err)
			}
		})
	}
}
