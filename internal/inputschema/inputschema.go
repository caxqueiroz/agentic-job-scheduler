// Package inputschema compiles a job's input schema (JSON Schema) and
// validates run inputs against it, without any network or file access.
//
// Only references inside the schema itself ("#..." fragments) are allowed.
// The compiler's loader refuses every URL, so a schema can never make the
// API fetch anything, and errors never echo input values.
package inputschema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
)

// resourceURL names the in-memory schema resource.
const resourceURL = "urn:ajs:input-schema"

// SpecKey is the top-level key of a job spec holding the input schema.
const SpecKey = "input_schema"

// allowedMetaSchemas are the drafts the library embeds, so naming them never
// loads anything.
var allowedMetaSchemas = []string{
	"https://json-schema.org/draft/2020-12/schema",
	"https://json-schema.org/draft/2019-09/schema",
	"http://json-schema.org/draft-07/schema",
}

// refKeywords hold URI references to other schemas.
var refKeywords = []string{"$ref", "$dynamicRef", "$recursiveRef"}

// ErrLoadRefused is returned by the loader for every URL.
var ErrLoadRefused = errors.New("loading external schemas is disabled")

type noLoader struct{}

func (noLoader) Load(url string) (any, error) {
	return nil, fmt.Errorf("%w: %s", ErrLoadRefused, url)
}

// Schema is a compiled input schema. A nil *Schema accepts any object.
type Schema struct {
	s *jsonschema.Schema
}

// FromSpec compiles spec["input_schema"]. It returns nil when the spec has
// no input schema.
func FromSpec(specJSON []byte) (*Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(specJSON))
	if err != nil {
		return nil, fmt.Errorf("parse spec: %w", err)
	}
	spec, ok := doc.(map[string]any)
	if !ok {
		return nil, errors.New("spec must be a JSON object")
	}
	raw, ok := spec[SpecKey]
	if !ok || raw == nil {
		return nil, nil
	}
	return compile(raw)
}

func compile(doc any) (*Schema, error) {
	switch doc.(type) {
	case map[string]any, bool:
	default:
		return nil, errors.New("input_schema must be a JSON object or boolean")
	}
	if err := checkLocal(doc, ""); err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	c.UseLoader(noLoader{})
	if err := c.AddResource(resourceURL, doc); err != nil {
		return nil, fmt.Errorf("add input schema: %w", err)
	}
	s, err := c.Compile(resourceURL)
	if err != nil {
		return nil, fmt.Errorf("compile input schema: %w", err)
	}
	return &Schema{s: s}, nil
}

// checkLocal rejects references outside the schema and unknown meta-schemas.
func checkLocal(v any, path string) error {
	switch t := v.(type) {
	case map[string]any:
		for _, k := range refKeywords {
			ref, ok := t[k]
			if !ok {
				continue
			}
			s, isStr := ref.(string)
			if !isStr || !strings.HasPrefix(s, "#") {
				return fmt.Errorf("input_schema%s/%s: only local references (\"#...\") are allowed", path, k)
			}
		}
		if ms, ok := t["$schema"]; ok {
			s, isStr := ms.(string)
			if !isStr || !slices.Contains(allowedMetaSchemas, strings.TrimSuffix(s, "#")) {
				return fmt.Errorf("input_schema%s/$schema: unsupported meta-schema; use draft 2020-12, 2019-09 or 07", path)
			}
		}
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if err := checkLocal(t[k], path+"/"+k); err != nil {
				return err
			}
		}
	case []any:
		for i, e := range t {
			if err := checkLocal(e, fmt.Sprintf("%s/%d", path, i)); err != nil {
				return err
			}
		}
	}
	return nil
}

// ValidationError lists why inputs do not match the schema. Messages name
// the input location and the failed keyword, never the input values.
type ValidationError struct {
	Problems []string
}

func (e *ValidationError) Error() string {
	return "inputs do not match the input schema: " + strings.Join(e.Problems, "; ")
}

// Validate checks inputs (a JSON object) against the schema.
func (s *Schema) Validate(inputsJSON []byte) error {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(inputsJSON))
	if err != nil {
		return fmt.Errorf("parse inputs: %w", err)
	}
	if _, ok := doc.(map[string]any); !ok {
		return &ValidationError{Problems: []string{"inputs must be a JSON object"}}
	}
	if s == nil {
		return nil
	}
	err = s.s.Validate(doc)
	if err == nil {
		return nil
	}
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return fmt.Errorf("validate inputs: %w", err)
	}
	problems := []string{}
	collect(ve, &problems)
	if len(problems) == 0 {
		problems = append(problems, "inputs are not valid")
	}
	return &ValidationError{Problems: problems}
}

func collect(e *jsonschema.ValidationError, out *[]string) {
	if len(e.Causes) == 0 {
		loc := "/" + strings.Join(e.InstanceLocation, "/")
		keyword := "schema"
		if e.ErrorKind != nil {
			if kp := e.ErrorKind.KeywordPath(); len(kp) > 0 {
				keyword = kp[len(kp)-1]
			}
		}
		msg := fmt.Sprintf("%s: fails %q", loc, keyword)
		// Add detail only where it comes from the schema or is a type name.
		switch k := e.ErrorKind.(type) {
		case *kind.Required:
			msg += fmt.Sprintf(" (missing %s)", strings.Join(k.Missing, ", "))
		case *kind.Type:
			msg += fmt.Sprintf(" (got %s, want %s)", k.Got, strings.Join(k.Want, " or "))
		case *kind.AdditionalProperties:
			msg += fmt.Sprintf(" (%d unexpected properties)", len(k.Properties))
		}
		*out = append(*out, msg)
		return
	}
	for _, c := range e.Causes {
		collect(c, out)
	}
}

// Canonical returns compact JSON with sorted object keys, used for digests.
func Canonical(v any) ([]byte, error) {
	// encoding/json sorts map keys.
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("encode canonical json: %w", err)
	}
	return b, nil
}
