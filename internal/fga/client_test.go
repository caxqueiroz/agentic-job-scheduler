package fga

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	fgamodel "github.com/caxqueiroz/agentic-job-scheduler/fga"
	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

func TestEmbeddedModelJSON(t *testing.T) {
	var doc struct {
		SchemaVersion   string `json:"schema_version"`
		TypeDefinitions []struct {
			Type string `json:"type"`
		} `json:"type_definitions"`
	}
	if err := json.Unmarshal(fgamodel.ModelJSON, &doc); err != nil {
		t.Fatalf("unmarshal embedded model.json: %v", err)
	}
	if doc.SchemaVersion != "1.1" {
		t.Fatalf("schema_version = %q, want 1.1", doc.SchemaVersion)
	}
	var types []string
	for _, td := range doc.TypeDefinitions {
		types = append(types, td.Type)
	}
	want := []string{"user", "group", "namespace", "job"}
	if !slices.Equal(types, want) {
		t.Fatalf("types = %v, want %v", types, want)
	}
}

func TestMemoryAuthorizerModel(t *testing.T) {
	m := NewMemory(
		auth.Tuple{User: "user:alice", Relation: "admin", Object: "namespace:ns-a"},
		auth.Tuple{User: "user:bob", Relation: "approver", Object: "namespace:ns-a"},
		auth.Tuple{User: "user:carol", Relation: "runner", Object: "namespace:ns-a"},
		auth.Tuple{User: "user:dave", Relation: "viewer", Object: "namespace:ns-a"},
		auth.Tuple{User: "user:erin", Relation: "member", Object: "group:ops"},
		auth.Tuple{User: "group:ops#member", Relation: "member", Object: "group:platform"},
		auth.Tuple{User: "group:platform#member", Relation: "runner", Object: "namespace:ns-b"},
		auth.Tuple{User: "namespace:ns-a", Relation: "namespace", Object: "job:job-1"},
	)

	cases := []struct {
		name     string
		subject  string
		relation string
		object   string
		want     bool
	}{
		{"admin can_admin", "user:alice", "can_admin", "namespace:ns-a", true},
		{"admin can_approve", "user:alice", "can_approve", "namespace:ns-a", true},
		{"admin can_run", "user:alice", "can_run", "namespace:ns-a", true},
		{"admin can_read", "user:alice", "can_read", "namespace:ns-a", true},
		{"admin cross-ns denied", "user:alice", "can_read", "namespace:ns-b", false},
		{"approver can_approve", "user:bob", "can_approve", "namespace:ns-a", true},
		{"approver can_read", "user:bob", "can_read", "namespace:ns-a", true},
		{"approver cannot run", "user:bob", "can_run", "namespace:ns-a", false},
		{"approver cannot admin", "user:bob", "can_admin", "namespace:ns-a", false},
		{"runner can_run", "user:carol", "can_run", "namespace:ns-a", true},
		{"runner can_read", "user:carol", "can_read", "namespace:ns-a", true},
		{"runner cannot approve", "user:carol", "can_approve", "namespace:ns-a", false},
		{"viewer can_read", "user:dave", "can_read", "namespace:ns-a", true},
		{"viewer cannot run", "user:dave", "can_run", "namespace:ns-a", false},
		{"nested group runner can_run", "user:erin", "can_run", "namespace:ns-b", true},
		{"nested group runner can_read", "user:erin", "can_read", "namespace:ns-b", true},
		{"nested group runner cannot approve", "user:erin", "can_approve", "namespace:ns-b", false},
		{"job inherits viewer", "user:dave", "can_read", "job:job-1", true},
		{"job inherits viewer no run", "user:dave", "can_run", "job:job-1", false},
		{"job inherits admin", "user:alice", "can_admin", "job:job-1", true},
	}

	ctx := context.Background()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := m.Check(ctx, auth.CheckRequest{
				Subject: tc.subject, Relation: tc.relation, Object: tc.object,
			})
			if err != nil {
				t.Fatalf("Check error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("Check(%s, %s, %s) = %v, want %v", tc.subject, tc.relation, tc.object, got, tc.want)
			}
		})
	}

	objs, err := m.ListObjects(ctx, "user:erin", "can_read", "namespace")
	if err != nil {
		t.Fatalf("ListObjects error: %v", err)
	}
	if !slices.Equal(objs, []string{"namespace:ns-b"}) {
		t.Fatalf("ListObjects = %v, want [namespace:ns-b]", objs)
	}

	m.SetError(errors.New("down"))
	if _, err := m.Check(ctx, auth.CheckRequest{Subject: "user:alice", Relation: "can_read", Object: "namespace:ns-a"}); err == nil {
		t.Fatal("expected error when injected")
	}
}

type handlerTransport struct {
	h http.Handler
}

func (t handlerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	t.h.ServeHTTP(rec, req)
	res := rec.Result()
	res.Request = req
	return res, nil
}

func TestClientHTTPAndSync(t *testing.T) {
	var (
		authHeader  string
		storeExists bool
		modelWrites int
		lastWrite   string
	)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader = r.Header.Get("Authorization")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/healthz":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"SERVING"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/stores":
			if storeExists {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"stores": []map[string]string{{"id": "store-1", "name": "ajs"}},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"stores": []any{}})
		case r.Method == http.MethodPost && r.URL.Path == "/stores":
			storeExists = true
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{"id": "store-1", "name": "ajs"})
		case r.Method == http.MethodGet && r.URL.Path == "/stores/store-1":
			_ = json.NewEncoder(w).Encode(map[string]string{"id": "store-1", "name": "ajs"})
		case r.Method == http.MethodGet && r.URL.Path == "/stores/store-1/authorization-models":
			if modelWrites == 0 {
				_ = json.NewEncoder(w).Encode(map[string]any{"authorization_models": []any{}})
				return
			}
			var model map[string]any
			_ = json.Unmarshal(fgamodel.ModelJSON, &model)
			model["id"] = "model-1"
			_ = json.NewEncoder(w).Encode(map[string]any{"authorization_models": []any{model}})
		case r.Method == http.MethodPost && r.URL.Path == "/stores/store-1/authorization-models":
			modelWrites++
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{"authorization_model_id": "model-1"})
		case r.Method == http.MethodPost && r.URL.Path == "/stores/store-1/check":
			var req struct {
				TupleKey    tupleKey `json:"tuple_key"`
				Consistency string   `json:"consistency"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Consistency != higherConsistency {
				http.Error(w, "missing consistency", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]bool{"allowed": req.TupleKey.Relation == "can_read"})
		case r.Method == http.MethodPost && r.URL.Path == "/stores/store-1/batch-check":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"result": map[string]any{
					"0": map[string]bool{"allowed": true},
					"1": map[string]bool{"allowed": false},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/stores/store-1/list-objects":
			_ = json.NewEncoder(w).Encode(map[string]any{"objects": []string{"namespace:ns-1"}})
		case r.Method == http.MethodPost && r.URL.Path == "/stores/store-1/read":
			var req struct {
				ContinuationToken string `json:"continuation_token"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.ContinuationToken == "" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"tuples":             []any{map[string]any{"key": tupleKey{User: "user:u1", Relation: "viewer", Object: "namespace:ns-1"}}},
					"continuation_token": "page2",
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tuples": []any{map[string]any{"key": tupleKey{User: "user:u2", Relation: "admin", Object: "namespace:ns-1"}}},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/stores/store-1/write":
			var raw json.RawMessage
			_ = json.NewDecoder(r.Body).Decode(&raw)
			lastWrite = string(raw)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	})

	hc := &http.Client{Transport: handlerTransport{h: handler}}
	c, err := NewClient(Config{BaseURL: "http://fga.test", APIToken: "secret-fga-token", HTTPClient: hc})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	ctx := context.Background()
	res, err := c.SyncStoreAndModel(ctx, SyncOptions{AutoSync: true})
	if err != nil {
		t.Fatalf("first SyncStoreAndModel: %v", err)
	}
	if !res.CreatedStore || !res.CreatedModel || res.StoreID != "store-1" || res.ModelID != "model-1" {
		t.Fatalf("unexpected sync result: %+v", res)
	}
	if authHeader != "Bearer secret-fga-token" {
		t.Fatalf("Authorization = %q, want Bearer token", authHeader)
	}

	// Second sync should reuse existing store and model without writing a new one.
	c2, err := NewClient(Config{BaseURL: "http://fga.test", APIToken: "secret-fga-token", HTTPClient: hc})
	if err != nil {
		t.Fatalf("NewClient 2: %v", err)
	}
	res2, err := c2.SyncStoreAndModel(ctx, SyncOptions{AutoSync: true})
	if err != nil {
		t.Fatalf("second SyncStoreAndModel: %v", err)
	}
	if res2.CreatedStore || res2.CreatedModel || modelWrites != 1 {
		t.Fatalf("expected idempotent sync, got %+v (writes=%d)", res2, modelWrites)
	}

	ok, err := c.Check(ctx, auth.CheckRequest{Subject: "user:u1", Relation: "can_read", Object: "namespace:ns-1"})
	if err != nil || !ok {
		t.Fatalf("Check = (%v, %v), want (true, nil)", ok, err)
	}
	batch, err := c.BatchCheck(ctx, []auth.CheckRequest{
		{Subject: "user:u1", Relation: "can_read", Object: "namespace:ns-1"},
		{Subject: "user:u1", Relation: "can_admin", Object: "namespace:ns-1"},
	})
	if err != nil || !slices.Equal(batch, []bool{true, false}) {
		t.Fatalf("BatchCheck = (%v, %v), want ([true false], nil)", batch, err)
	}
	objs, err := c.ListObjects(ctx, "user:u1", "can_read", "namespace")
	if err != nil || !slices.Equal(objs, []string{"namespace:ns-1"}) {
		t.Fatalf("ListObjects = (%v, %v)", objs, err)
	}
	tuples, err := c.ReadTuples(ctx, "namespace:ns-1")
	if err != nil || len(tuples) != 2 {
		t.Fatalf("ReadTuples = (%v, %v), want 2 tuples across 2 pages", tuples, err)
	}
	if err := c.WriteTuples(ctx, []auth.Tuple{{User: "user:u1", Relation: "viewer", Object: "namespace:ns-1"}}, nil); err != nil {
		t.Fatalf("WriteTuples: %v", err)
	}
	if !strings.Contains(lastWrite, `"on_duplicate":"ignore"`) {
		t.Fatalf("expected on_duplicate ignore in write payload, got %s", lastWrite)
	}
	if err := c.Ping(ctx); err != nil {
		t.Fatalf("Ping: %v", err)
	}
}

func TestIsLoopbackURL(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{"http://localhost:8080", true},
		{"http://127.0.0.1:8080", true},
		{"http://[::1]:8080", true},
		{"http://openfga:8080", false},
		{"https://fga.example.test", false},
	}
	for _, tc := range cases {
		if got := IsLoopbackURL(tc.raw); got != tc.want {
			t.Errorf("IsLoopbackURL(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}
