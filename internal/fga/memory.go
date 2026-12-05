package fga

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

// Memory is an in-memory evaluator of fga/model.fga for unit tests. It
// supports user, transitive group#member, namespace roles, and job inheritance.
type Memory struct {
	mu     sync.RWMutex
	tuples map[auth.Tuple]struct{}
	err    error
}

var _ auth.Authorizer = (*Memory)(nil)

// NewMemory returns an empty in-memory Authorizer seeded with tuples.
func NewMemory(tuples ...auth.Tuple) *Memory {
	m := &Memory{tuples: make(map[auth.Tuple]struct{}, len(tuples))}
	for _, t := range tuples {
		m.tuples[t] = struct{}{}
	}
	return m
}

// SetError makes every Authorizer call fail with err (for testing fail-closed
// behavior). Pass nil to restore normal operation.
func (m *Memory) SetError(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.err = err
}

// Check evaluates req against the stored tuples using fga/model.fga rules.
func (m *Memory) Check(_ context.Context, req auth.CheckRequest) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.err != nil {
		return false, m.err
	}
	return m.checkLocked(req.Subject, req.Relation, req.Object), nil
}

// BatchCheck evaluates every check in reqs.
func (m *Memory) BatchCheck(_ context.Context, reqs []auth.CheckRequest) ([]bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.err != nil {
		return nil, m.err
	}
	out := make([]bool, len(reqs))
	for i, r := range reqs {
		out[i] = m.checkLocked(r.Subject, r.Relation, r.Object)
	}
	return out, nil
}

// ListObjects returns all known objects of objectType where subject holds relation.
func (m *Memory) ListObjects(_ context.Context, subject, relation, objectType string) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.err != nil {
		return nil, m.err
	}
	prefix := objectType + ":"
	seen := map[string]struct{}{}
	for t := range m.tuples {
		if strings.HasPrefix(t.Object, prefix) {
			seen[t.Object] = struct{}{}
		}
	}
	var out []string
	for obj := range seen {
		if m.checkLocked(subject, relation, obj) {
			out = append(out, obj)
		}
	}
	slices.Sort(out)
	return out, nil
}

// ReadTuples returns all stored tuples matching object (or all tuples if empty).
func (m *Memory) ReadTuples(_ context.Context, object string) ([]auth.Tuple, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.err != nil {
		return nil, m.err
	}
	var out []auth.Tuple
	for t := range m.tuples {
		if object == "" || t.Object == object {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b auth.Tuple) int {
		if a.Object != b.Object {
			return strings.Compare(a.Object, b.Object)
		}
		if a.Relation != b.Relation {
			return strings.Compare(a.Relation, b.Relation)
		}
		return strings.Compare(a.User, b.User)
	})
	return out, nil
}

// WriteTuples applies writes and deletes atomically.
func (m *Memory) WriteTuples(_ context.Context, writes, deletes []auth.Tuple) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	for _, t := range deletes {
		delete(m.tuples, t)
	}
	for _, t := range writes {
		m.tuples[t] = struct{}{}
	}
	return nil
}

// Ping returns the injected error if any.
func (m *Memory) Ping(_ context.Context) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.err
}

func (m *Memory) checkLocked(subject, relation, object string) bool {
	objType, _, ok := strings.Cut(object, ":")
	if !ok {
		return false
	}
	switch objType {
	case "namespace":
		return m.checkNamespaceLocked(subject, relation, object)
	case "job":
		return m.checkJobLocked(subject, relation, object)
	case "group":
		if relation != "member" {
			return false
		}
		return m.inGroupLocked(subject, object, map[string]bool{})
	default:
		return false
	}
}

func (m *Memory) checkNamespaceLocked(subject, relation, nsObj string) bool {
	for _, r := range expandRoleRelation(relation) {
		if m.hasDirectOrGroupRoleLocked(subject, r, nsObj) {
			return true
		}
	}
	return false
}

func (m *Memory) checkJobLocked(subject, relation, jobObj string) bool {
	roles := expandRoleRelation(relation)
	for _, r := range roles {
		if m.hasDirectOrGroupRoleLocked(subject, r, jobObj) {
			return true
		}
	}
	for t := range m.tuples {
		if t.Object == jobObj && t.Relation == "namespace" && strings.HasPrefix(t.User, "namespace:") {
			for _, r := range roles {
				if m.hasDirectOrGroupRoleLocked(subject, r, t.User) {
					return true
				}
			}
		}
	}
	return false
}

func expandRoleRelation(rel string) []string {
	switch rel {
	case "can_admin", "admin":
		return []string{"admin"}
	case "can_approve":
		return []string{"approver", "admin"}
	case "approver":
		return []string{"approver"}
	case "can_run":
		return []string{"runner", "admin"}
	case "runner":
		return []string{"runner"}
	case "can_read":
		return []string{"viewer", "runner", "approver", "admin"}
	case "viewer":
		return []string{"viewer"}
	default:
		return nil
	}
}

func (m *Memory) hasDirectOrGroupRoleLocked(subject, role, object string) bool {
	if _, ok := m.tuples[auth.Tuple{User: subject, Relation: role, Object: object}]; ok {
		return true
	}
	for t := range m.tuples {
		if t.Object == object && t.Relation == role {
			if groupObj, ok := strings.CutSuffix(t.User, "#member"); ok && strings.HasPrefix(groupObj, "group:") {
				if m.inGroupLocked(subject, groupObj, map[string]bool{}) {
					return true
				}
			}
		}
	}
	return false
}

func (m *Memory) inGroupLocked(subject, groupObj string, visited map[string]bool) bool {
	if visited[groupObj] {
		return false
	}
	visited[groupObj] = true
	if _, ok := m.tuples[auth.Tuple{User: subject, Relation: "member", Object: groupObj}]; ok {
		return true
	}
	for t := range m.tuples {
		if t.Object == groupObj && t.Relation == "member" {
			if subGroup, ok := strings.CutSuffix(t.User, "#member"); ok && strings.HasPrefix(subGroup, "group:") {
				if m.inGroupLocked(subject, subGroup, visited) {
					return true
				}
			}
		}
	}
	return false
}
