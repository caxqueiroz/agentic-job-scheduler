package auth

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
)

// NamespaceRole is a role granted directly on a namespace in OpenFGA.
type NamespaceRole string

// Namespace roles matching fga/model.fga.
const (
	RoleViewer   NamespaceRole = "viewer"
	RoleRunner   NamespaceRole = "runner"
	RoleApprover NamespaceRole = "approver"
	RoleAdmin    NamespaceRole = "admin"
)

// AllNamespaceRoles lists every valid namespace role in canonical order.
var AllNamespaceRoles = []NamespaceRole{RoleViewer, RoleRunner, RoleApprover, RoleAdmin}

// ParseNamespaceRole validates a namespace role name.
func ParseNamespaceRole(s string) (NamespaceRole, error) {
	r := NamespaceRole(s)
	if !slices.Contains(AllNamespaceRoles, r) {
		return "", fmt.Errorf("unknown namespace role %q", s)
	}
	return r, nil
}

// ScopeRelation returns the OpenFGA relation for an API scope.
func ScopeRelation(s Scope) (string, error) {
	switch s {
	case ScopeRead:
		return "can_read", nil
	case ScopeRun:
		return "can_run", nil
	case ScopeApprove:
		return "can_approve", nil
	case ScopeAdmin:
		return "can_admin", nil
	default:
		return "", fmt.Errorf("unknown scope %q", s)
	}
}

// UserSubject formats a user ID as an OpenFGA subject ("user:<uuid>").
func UserSubject(userID uuid.UUID) string {
	return "user:" + userID.String()
}

// GroupSubject formats a group ID as an OpenFGA member userset ("group:<id>#member").
func GroupSubject(groupID string) string {
	return "group:" + groupID + "#member"
}

// NamespaceObject formats a namespace ID as an OpenFGA object ("namespace:<uuid>").
func NamespaceObject(namespaceID uuid.UUID) string {
	return "namespace:" + namespaceID.String()
}

// ParseNamespaceObject extracts the UUID from an OpenFGA "namespace:<uuid>" object.
func ParseNamespaceObject(obj string) (uuid.UUID, bool) {
	raw, ok := strings.CutPrefix(obj, "namespace:")
	if !ok {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, false
	}
	return id, true
}

// ParseUserSubject extracts the UUID from an OpenFGA "user:<uuid>" subject.
func ParseUserSubject(sub string) (uuid.UUID, bool) {
	raw, ok := strings.CutPrefix(sub, "user:")
	if !ok {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, false
	}
	return id, true
}

// CheckRequest is one OpenFGA permission check.
type CheckRequest struct {
	Subject  string
	Relation string
	Object   string
}

// Tuple is one OpenFGA relationship tuple.
type Tuple struct {
	User     string
	Relation string
	Object   string
}

// Authorizer evaluates and manages OpenFGA permissions.
type Authorizer interface {
	Check(ctx context.Context, req CheckRequest) (bool, error)
	BatchCheck(ctx context.Context, reqs []CheckRequest) ([]bool, error)
	ListObjects(ctx context.Context, subject, relation, objectType string) ([]string, error)
	ReadTuples(ctx context.Context, object string) ([]Tuple, error)
	WriteTuples(ctx context.Context, writes, deletes []Tuple) error
	Ping(ctx context.Context) error
}
