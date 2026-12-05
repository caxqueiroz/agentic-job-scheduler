package fga

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"

	fgamodel "github.com/caxqueiroz/agentic-job-scheduler/fga"
)

// DefaultStoreName is used when AJS_FGA_STORE_NAME is unset during auto-sync.
const DefaultStoreName = "ajs"

// SyncOptions controls how SyncStoreAndModel locates or creates the OpenFGA
// store and authorization model.
type SyncOptions struct {
	StoreName string
	AutoSync  bool
}

// SyncResult reports the store and authorization model IDs ready for use.
type SyncResult struct {
	StoreID      string
	ModelID      string
	CreatedStore bool
	CreatedModel bool
}

// SyncStoreAndModel verifies the configured store/model or (when AutoSync is
// true) creates the store and writes the embedded fga/model.json if needed.
// It updates c.storeID and c.modelID on success.
func (c *Client) SyncStoreAndModel(ctx context.Context, opts SyncOptions) (SyncResult, error) {
	storeName := opts.StoreName
	if storeName == "" {
		storeName = DefaultStoreName
	}

	var res SyncResult
	if c.storeID != "" {
		if err := c.verifyStore(ctx, c.storeID); err != nil {
			return SyncResult{}, err
		}
		res.StoreID = c.storeID
	} else {
		if !opts.AutoSync {
			return SyncResult{}, errors.New("fga store ID is required when auto-sync is off")
		}
		id, created, err := c.ensureStore(ctx, storeName)
		if err != nil {
			return SyncResult{}, err
		}
		c.storeID = id
		res.StoreID = id
		res.CreatedStore = created
	}

	if c.modelID != "" {
		if err := c.verifyModel(ctx, c.storeID, c.modelID); err != nil {
			return SyncResult{}, err
		}
		res.ModelID = c.modelID
		return res, nil
	}

	modelID, created, err := c.ensureModel(ctx, c.storeID, opts.AutoSync)
	if err != nil {
		return SyncResult{}, err
	}
	c.modelID = modelID
	res.ModelID = modelID
	res.CreatedModel = created
	return res, nil
}

func (c *Client) verifyStore(ctx context.Context, storeID string) error {
	var resp struct {
		ID string `json:"id"`
	}
	if err := c.doJSON(ctx, "get_store", http.MethodGet, "/stores/"+url.PathEscape(storeID), nil, &resp); err != nil {
		return fmt.Errorf("verify store %q: %w", storeID, err)
	}
	return nil
}

func (c *Client) ensureStore(ctx context.Context, name string) (string, bool, error) {
	var token string
	for {
		path := "/stores?page_size=100"
		if token != "" {
			path += "&continuation_token=" + url.QueryEscape(token)
		}
		var resp struct {
			Stores []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"stores"`
			ContinuationToken string `json:"continuation_token"`
		}
		if err := c.doJSON(ctx, "list_stores", http.MethodGet, path, nil, &resp); err != nil {
			return "", false, err
		}
		for _, s := range resp.Stores {
			if s.Name == name {
				return s.ID, false, nil
			}
		}
		if resp.ContinuationToken == "" {
			break
		}
		token = resp.ContinuationToken
	}

	var created struct {
		ID string `json:"id"`
	}
	if err := c.doJSON(ctx, "create_store", http.MethodPost, "/stores", map[string]string{"name": name}, &created); err != nil {
		return "", false, err
	}
	return created.ID, true, nil
}

func (c *Client) verifyModel(ctx context.Context, storeID, modelID string) error {
	var resp struct {
		AuthorizationModel struct {
			ID string `json:"id"`
		} `json:"authorization_model"`
	}
	path := "/stores/" + url.PathEscape(storeID) + "/authorization-models/" + url.PathEscape(modelID)
	if err := c.doJSON(ctx, "get_model", http.MethodGet, path, nil, &resp); err != nil {
		return fmt.Errorf("verify authorization model %q: %w", modelID, err)
	}
	return nil
}

func (c *Client) ensureModel(ctx context.Context, storeID string, autoSync bool) (string, bool, error) {
	want, err := canonicalModelBytes(fgamodel.ModelJSON)
	if err != nil {
		return "", false, fmt.Errorf("parse embedded model: %w", err)
	}

	var list struct {
		AuthorizationModels []struct {
			ID              string          `json:"id"`
			SchemaVersion   string          `json:"schema_version"`
			TypeDefinitions json.RawMessage `json:"type_definitions"`
		} `json:"authorization_models"`
	}
	path := "/stores/" + url.PathEscape(storeID) + "/authorization-models?page_size=1"
	if err := c.doJSON(ctx, "list_models", http.MethodGet, path, nil, &list); err != nil {
		return "", false, err
	}
	if len(list.AuthorizationModels) > 0 {
		latest := list.AuthorizationModels[0]
		if !autoSync {
			return latest.ID, false, nil
		}
		latestRaw, err := json.Marshal(struct {
			SchemaVersion   string          `json:"schema_version"`
			TypeDefinitions json.RawMessage `json:"type_definitions"`
		}{
			SchemaVersion:   latest.SchemaVersion,
			TypeDefinitions: latest.TypeDefinitions,
		})
		if err == nil {
			if got, err := canonicalModelBytes(latestRaw); err == nil && bytes.Equal(got, want) {
				return latest.ID, false, nil
			}
		}
	} else if !autoSync {
		return "", false, errors.New("fga store has no authorization model and auto-sync is off")
	}

	var modelPayload json.RawMessage = fgamodel.ModelJSON
	var written struct {
		AuthorizationModelID string `json:"authorization_model_id"`
	}
	writePath := "/stores/" + url.PathEscape(storeID) + "/authorization-models"
	if err := c.doJSON(ctx, "write_model", http.MethodPost, writePath, modelPayload, &written); err != nil {
		return "", false, err
	}
	return written.AuthorizationModelID, true, nil
}

// canonicalModelBytes normalizes an OpenFGA model JSON document (schema_version
// + type_definitions) so semantic comparisons are insensitive to whitespace or
// key order.
func canonicalModelBytes(raw []byte) ([]byte, error) {
	var doc struct {
		SchemaVersion   string `json:"schema_version"`
		TypeDefinitions any    `json:"type_definitions"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return json.Marshal(doc)
}
