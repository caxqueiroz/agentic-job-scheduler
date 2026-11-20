// Package jobspec decodes job specs built by the Python SDK and checks their
// content-hash version.
package jobspec

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
)

// SpecFormat is the job spec format this package understands.
const SpecFormat = 1

// VersionPrefix starts every spec version.
const VersionPrefix = "sha256:"

// Decode parses a job spec in proto3 JSON form. Unknown fields and unknown
// enum names are errors, so a spec from a newer SDK is never half-read.
func Decode(data []byte) (*ajsv1.JobSpec, error) {
	spec := &ajsv1.JobSpec{}
	if err := protojson.Unmarshal(data, spec); err != nil {
		return nil, fmt.Errorf("decode job spec: %w", err)
	}
	if got := spec.GetSpecFormat(); got != SpecFormat {
		return nil, fmt.Errorf("decode job spec: spec format %d is not supported (want %d)", got, SpecFormat)
	}
	return spec, nil
}

// ComputeVersion returns the content hash of spec: the SHA-256 of the RFC
// 8785 canonical JSON of its proto3 JSON form, with version cleared and
// default values omitted. It matches ajs.compute_version in the Python SDK.
func ComputeVersion(spec *ajsv1.JobSpec) (string, error) {
	clone, ok := proto.Clone(spec).(*ajsv1.JobSpec)
	if !ok {
		return "", fmt.Errorf("compute version: unexpected clone type %T", clone)
	}
	clone.Version = ""
	data, err := protojson.Marshal(clone)
	if err != nil {
		return "", fmt.Errorf("compute version: marshal: %w", err)
	}
	canonical, err := Canonicalize(data)
	if err != nil {
		return "", fmt.Errorf("compute version: canonicalize: %w", err)
	}
	sum := sha256.Sum256(canonical)
	return VersionPrefix + hex.EncodeToString(sum[:]), nil
}

// Verify checks that spec's version matches its content.
func Verify(spec *ajsv1.JobSpec) error {
	want, err := ComputeVersion(spec)
	if err != nil {
		return err
	}
	if got := spec.GetVersion(); got != want {
		return fmt.Errorf("job spec %q: version %q does not match its content (%q)", spec.GetName(), got, want)
	}
	return nil
}

// DecodeVerified decodes a job spec and checks its version.
func DecodeVerified(data []byte) (*ajsv1.JobSpec, error) {
	spec, err := Decode(data)
	if err != nil {
		return nil, err
	}
	if err := Verify(spec); err != nil {
		return nil, err
	}
	return spec, nil
}
