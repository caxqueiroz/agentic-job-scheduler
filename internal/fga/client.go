// Package fga talks to OpenFGA over HTTP to evaluate and manage permissions.
package fga

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/caxqueiroz/agentic-job-scheduler/internal/auth"
)

const (
	tracerName           = "github.com/caxqueiroz/agentic-job-scheduler/internal/fga"
	defaultHTTPTimeout   = 5 * time.Second
	maxErrorBodyBytes    = 2048
	maxResponseBodyBytes = 4 << 20 // 4 MiB
	higherConsistency    = "HIGHER_CONSISTENCY"
)

// Config configures an OpenFGA HTTP client.
type Config struct {
	BaseURL    string
	APIToken   string
	StoreID    string
	ModelID    string
	HTTPClient *http.Client
	Metrics    *Metrics
}

// Client calls OpenFGA's HTTP API and implements auth.Authorizer.
type Client struct {
	baseURL  string
	apiToken string
	storeID  string
	modelID  string
	http     *http.Client
	metrics  *Metrics
	tracer   trace.Tracer
}

var _ auth.Authorizer = (*Client)(nil)

// NewClient constructs a Client for a configured OpenFGA store and model.
func NewClient(cfg Config) (*Client, error) {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		return nil, errors.New("fga base URL is required")
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("invalid fga base URL %q", cfg.BaseURL)
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: defaultHTTPTimeout}
	}
	return &Client{
		baseURL:  base,
		apiToken: cfg.APIToken,
		storeID:  cfg.StoreID,
		modelID:  cfg.ModelID,
		http:     hc,
		metrics:  cfg.Metrics,
		tracer:   otel.Tracer(tracerName),
	}, nil
}

// StoreID returns the configured OpenFGA store ID.
func (c *Client) StoreID() string { return c.storeID }

// ModelID returns the configured OpenFGA authorization model ID.
func (c *Client) ModelID() string { return c.modelID }

// IsLoopbackURL reports whether rawURL points to localhost or a loopback IP.
func IsLoopbackURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

type tupleKey struct {
	User     string `json:"user"`
	Relation string `json:"relation"`
	Object   string `json:"object"`
}

// Check evaluates a single OpenFGA relationship check with HIGHER_CONSISTENCY.
func (c *Client) Check(ctx context.Context, req auth.CheckRequest) (bool, error) {
	if err := c.requireStore(); err != nil {
		return false, err
	}
	payload := struct {
		TupleKey             tupleKey `json:"tuple_key"`
		AuthorizationModelID string   `json:"authorization_model_id,omitempty"`
		Consistency          string   `json:"consistency"`
	}{
		TupleKey:             tupleKey{User: req.Subject, Relation: req.Relation, Object: req.Object},
		AuthorizationModelID: c.modelID,
		Consistency:          higherConsistency,
	}
	var resp struct {
		Allowed bool `json:"allowed"`
	}
	if err := c.doJSON(ctx, "check", http.MethodPost, "/stores/"+url.PathEscape(c.storeID)+"/check", payload, &resp); err != nil {
		return false, err
	}
	return resp.Allowed, nil
}

// BatchCheck evaluates multiple checks in a single OpenFGA request.
func (c *Client) BatchCheck(ctx context.Context, reqs []auth.CheckRequest) ([]bool, error) {
	if len(reqs) == 0 {
		return nil, nil
	}
	if err := c.requireStore(); err != nil {
		return nil, err
	}
	type item struct {
		TupleKey      tupleKey `json:"tuple_key"`
		CorrelationID string   `json:"correlation_id"`
	}
	items := make([]item, len(reqs))
	for i, r := range reqs {
		items[i] = item{
			TupleKey:      tupleKey{User: r.Subject, Relation: r.Relation, Object: r.Object},
			CorrelationID: strconv.Itoa(i),
		}
	}
	payload := struct {
		Checks               []item `json:"checks"`
		AuthorizationModelID string `json:"authorization_model_id,omitempty"`
		Consistency          string `json:"consistency"`
	}{
		Checks:               items,
		AuthorizationModelID: c.modelID,
		Consistency:          higherConsistency,
	}
	var resp struct {
		Result map[string]struct {
			Allowed bool `json:"allowed"`
			Error   *struct {
				Message string `json:"message"`
			} `json:"error,omitempty"`
		} `json:"result"`
	}
	if err := c.doJSON(ctx, "batch_check", http.MethodPost, "/stores/"+url.PathEscape(c.storeID)+"/batch-check", payload, &resp); err != nil {
		return nil, err
	}
	out := make([]bool, len(reqs))
	for i := range reqs {
		r, ok := resp.Result[strconv.Itoa(i)]
		if !ok {
			return nil, fmt.Errorf("fga batch_check: missing result for check %d", i)
		}
		if r.Error != nil && r.Error.Message != "" {
			return nil, fmt.Errorf("fga batch_check check %d: %s", i, r.Error.Message)
		}
		out[i] = r.Allowed
	}
	return out, nil
}

// ListObjects returns all object IDs of objectType where subject has relation.
func (c *Client) ListObjects(ctx context.Context, subject, relation, objectType string) ([]string, error) {
	if err := c.requireStore(); err != nil {
		return nil, err
	}
	payload := struct {
		Type                 string `json:"type"`
		Relation             string `json:"relation"`
		User                 string `json:"user"`
		AuthorizationModelID string `json:"authorization_model_id,omitempty"`
		Consistency          string `json:"consistency"`
	}{
		Type:                 objectType,
		Relation:             relation,
		User:                 subject,
		AuthorizationModelID: c.modelID,
		Consistency:          higherConsistency,
	}
	var resp struct {
		Objects []string `json:"objects"`
	}
	if err := c.doJSON(ctx, "list_objects", http.MethodPost, "/stores/"+url.PathEscape(c.storeID)+"/list-objects", payload, &resp); err != nil {
		return nil, err
	}
	return resp.Objects, nil
}

// ReadTuples returns all stored tuples for object, following pagination.
func (c *Client) ReadTuples(ctx context.Context, object string) ([]auth.Tuple, error) {
	if err := c.requireStore(); err != nil {
		return nil, err
	}
	var (
		out   []auth.Tuple
		token string
	)
	for {
		payload := struct {
			TupleKey          map[string]string `json:"tuple_key,omitempty"`
			ContinuationToken string            `json:"continuation_token,omitempty"`
			Consistency       string            `json:"consistency"`
		}{
			ContinuationToken: token,
			Consistency:       higherConsistency,
		}
		if object != "" {
			payload.TupleKey = map[string]string{"object": object}
		}
		var resp struct {
			Tuples []struct {
				Key tupleKey `json:"key"`
			} `json:"tuples"`
			ContinuationToken string `json:"continuation_token"`
		}
		if err := c.doJSON(ctx, "read", http.MethodPost, "/stores/"+url.PathEscape(c.storeID)+"/read", payload, &resp); err != nil {
			return nil, err
		}
		for _, t := range resp.Tuples {
			out = append(out, auth.Tuple{
				User:     t.Key.User,
				Relation: t.Key.Relation,
				Object:   t.Key.Object,
			})
		}
		if resp.ContinuationToken == "" {
			return out, nil
		}
		token = resp.ContinuationToken
	}
}

// WriteTuples atomically writes and/or deletes tuples in OpenFGA. Duplicates
// on write and missing tuples on delete are ignored so retries are idempotent.
func (c *Client) WriteTuples(ctx context.Context, writes, deletes []auth.Tuple) error {
	if len(writes) == 0 && len(deletes) == 0 {
		return nil
	}
	if err := c.requireStore(); err != nil {
		return err
	}
	type writeBlock struct {
		TupleKeys   []tupleKey `json:"tuple_keys"`
		OnDuplicate string     `json:"on_duplicate,omitempty"`
	}
	type deleteBlock struct {
		TupleKeys []tupleKey `json:"tuple_keys"`
		OnMissing string     `json:"on_missing,omitempty"`
	}
	payload := struct {
		Writes               *writeBlock  `json:"writes,omitempty"`
		Deletes              *deleteBlock `json:"deletes,omitempty"`
		AuthorizationModelID string       `json:"authorization_model_id,omitempty"`
	}{
		AuthorizationModelID: c.modelID,
	}
	if len(writes) > 0 {
		keys := make([]tupleKey, len(writes))
		for i, t := range writes {
			keys[i] = tupleKey{User: t.User, Relation: t.Relation, Object: t.Object}
		}
		payload.Writes = &writeBlock{TupleKeys: keys, OnDuplicate: "ignore"}
	}
	if len(deletes) > 0 {
		keys := make([]tupleKey, len(deletes))
		for i, t := range deletes {
			keys[i] = tupleKey{User: t.User, Relation: t.Relation, Object: t.Object}
		}
		payload.Deletes = &deleteBlock{TupleKeys: keys, OnMissing: "ignore"}
	}
	return c.doJSON(ctx, "write", http.MethodPost, "/stores/"+url.PathEscape(c.storeID)+"/write", payload, nil)
}

// Ping checks whether OpenFGA answers its health endpoint.
func (c *Client) Ping(ctx context.Context) error {
	return c.doJSON(ctx, "healthz", http.MethodGet, "/healthz", nil, nil)
}

func (c *Client) requireStore() error {
	if c.storeID == "" {
		return errors.New("fga store ID is not configured")
	}
	return nil
}

func (c *Client) doJSON(ctx context.Context, op, method, path string, reqBody, respBody any) error {
	ctx, span := c.tracer.Start(ctx, "fga."+op, trace.WithAttributes(attribute.String("fga.op", op)))
	defer span.End()
	start := time.Now()

	var body io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "marshal request")
			c.metrics.Observe(ctx, op, "error", time.Since(start))
			return fmt.Errorf("fga %s: marshal request: %w", op, err)
		}
		body = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "build request")
		c.metrics.Observe(ctx, op, "error", time.Since(start))
		return fmt.Errorf("fga %s: build request: %w", op, err)
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if c.apiToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiToken)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "http error")
		c.metrics.Observe(ctx, op, "error", time.Since(start))
		return fmt.Errorf("fga %s: %w", op, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
		err := fmt.Errorf("fga %s: status %d: %s", op, resp.StatusCode, strings.TrimSpace(string(detail)))
		span.RecordError(err)
		span.SetStatus(codes.Error, http.StatusText(resp.StatusCode))
		c.metrics.Observe(ctx, op, "error", time.Since(start))
		return err
	}

	if respBody != nil {
		dec := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBodyBytes))
		if err := dec.Decode(respBody); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "decode response")
			c.metrics.Observe(ctx, op, "error", time.Since(start))
			return fmt.Errorf("fga %s: decode response: %w", op, err)
		}
	} else {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBodyBytes))
	}
	c.metrics.Observe(ctx, op, "ok", time.Since(start))
	return nil
}
