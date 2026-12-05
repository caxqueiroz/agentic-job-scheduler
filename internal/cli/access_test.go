package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect"

	ajsv1 "github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1"
	"github.com/caxqueiroz/agentic-job-scheduler/gen/ajs/v1/ajsv1connect"
)

type cliHandlerTransport struct{ h http.Handler }

func (t cliHandlerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	t.h.ServeHTTP(rec, req)
	res := rec.Result()
	res.Request = req
	return res, nil
}

type fakeAccessHandler struct {
	ajsv1connect.UnimplementedAccessServiceHandler
	granted []string
	revoked []string
}

func (f *fakeAccessHandler) ListNamespaceAccess(_ context.Context, _ *connect.Request[ajsv1.ListNamespaceAccessRequest]) (*connect.Response[ajsv1.ListNamespaceAccessResponse], error) {
	return connect.NewResponse(&ajsv1.ListNamespaceAccessResponse{
		Namespace: "default",
		Grants: []*ajsv1.AccessGrant{{
			SubjectKind: ajsv1.SubjectKind_SUBJECT_KIND_USER,
			SubjectId:   "11111111-1111-1111-1111-111111111111",
			DisplayName: "Alice",
			Email:       "alice@example.test",
			Role:        ajsv1.NamespaceRole_NAMESPACE_ROLE_VIEWER,
		}},
	}), nil
}

func (f *fakeAccessHandler) GrantNamespaceRole(_ context.Context, req *connect.Request[ajsv1.GrantNamespaceRoleRequest]) (*connect.Response[ajsv1.GrantNamespaceRoleResponse], error) {
	f.granted = append(f.granted, req.Msg.GetSubjectId()+":"+req.Msg.GetRole().String())
	return connect.NewResponse(&ajsv1.GrantNamespaceRoleResponse{}), nil
}

func (f *fakeAccessHandler) RevokeNamespaceRole(_ context.Context, req *connect.Request[ajsv1.RevokeNamespaceRoleRequest]) (*connect.Response[ajsv1.RevokeNamespaceRoleResponse], error) {
	f.revoked = append(f.revoked, req.Msg.GetSubjectId()+":"+req.Msg.GetRole().String())
	return connect.NewResponse(&ajsv1.RevokeNamespaceRoleResponse{}), nil
}

func (f *fakeAccessHandler) DisableUser(_ context.Context, req *connect.Request[ajsv1.DisableUserRequest]) (*connect.Response[ajsv1.DisableUserResponse], error) {
	return connect.NewResponse(&ajsv1.DisableUserResponse{
		User: &ajsv1.KnownUser{Id: req.Msg.GetUserId()},
	}), nil
}

func TestAccessCLI(t *testing.T) {
	fake := &fakeAccessHandler{}
	mux := http.NewServeMux()
	path, h := ajsv1connect.NewAccessServiceHandler(fake)
	mux.Handle(path, h)

	env := Env{
		HTTP: &http.Client{Transport: cliHandlerTransport{h: mux}},
		Getenv: func(k string) string {
			switch k {
			case "AJS_API_URL":
				return "http://api.test"
			case "AJS_TOKEN":
				return "ajs_testtoken"
			default:
				return ""
			}
		},
		ConfigDir: func() (string, error) { return t.TempDir(), nil },
	}
	logger := slog.New(slog.DiscardHandler)

	var out, errBuf bytes.Buffer
	if code := RunEnv([]string{"access", "list"}, &out, &errBuf, logger, env); code != exitOK {
		t.Fatalf("access list code = %d, stderr = %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "alice@example.test") {
		t.Fatalf("access list output = %q", out.String())
	}

	out.Reset()
	if code := RunEnv([]string{"access", "grant", "--group", "ops", "--role", "runner"}, &out, &errBuf, logger, env); code != exitOK {
		t.Fatalf("access grant code = %d, stderr = %s", code, errBuf.String())
	}
	if len(fake.granted) != 1 || fake.granted[0] != "ops:NAMESPACE_ROLE_RUNNER" {
		t.Fatalf("granted = %v", fake.granted)
	}

	out.Reset()
	if code := RunEnv([]string{"access", "revoke", "--group", "ops", "--role", "runner"}, &out, &errBuf, logger, env); code != exitOK {
		t.Fatalf("access revoke code = %d, stderr = %s", code, errBuf.String())
	}
	if len(fake.revoked) != 1 {
		t.Fatalf("revoked = %v", fake.revoked)
	}

	out.Reset()
	if code := RunEnv([]string{"access", "disable", "11111111-1111-1111-1111-111111111111"}, &out, &errBuf, logger, env); code != exitOK {
		t.Fatalf("access disable code = %d, stderr = %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "Disabled user") {
		t.Fatalf("disable output = %q", out.String())
	}
}

func TestFGASyncCLI(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /stores", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"stores": []any{}})
	})
	mux.HandleFunc("POST /stores", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]string{"id": "st-1", "name": "ajs"})
	})
	mux.HandleFunc("GET /stores/st-1/authorization-models", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"authorization_models": []any{}})
	})
	mux.HandleFunc("POST /stores/st-1/authorization-models", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]string{"authorization_model_id": "m-1"})
	})

	env := Env{
		HTTP: &http.Client{Transport: cliHandlerTransport{h: mux}},
		Getenv: func(k string) string {
			if k == "AJS_FGA_URL" {
				return "http://fga.test"
			}
			return ""
		},
	}
	var out, errBuf bytes.Buffer
	code := RunEnv([]string{"fga", "sync"}, &out, &errBuf, slog.New(slog.DiscardHandler), env)
	if code != exitOK {
		t.Fatalf("fga sync code = %d, stderr = %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "store_id=st-1 model_id=m-1") {
		t.Fatalf("output = %q", out.String())
	}
}
