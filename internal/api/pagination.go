package api

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
)

const (
	defaultPageSize = 50
	maxPageSize     = 500
)

// pageSize returns the effective page size for a requested one.
func pageSize(requested int32) (int32, error) {
	switch {
	case requested < 0:
		return 0, invalidArgument("page_size must not be negative")
	case requested == 0:
		return defaultPageSize, nil
	case requested > maxPageSize:
		return maxPageSize, nil
	default:
		return requested, nil
	}
}

// cursor is the position after the last returned row. Only the fields of
// the list it belongs to are set.
type cursor struct {
	CreatedAt time.Time `json:"t,omitzero"`
	ID        uuid.UUID `json:"i,omitzero"`
	Name      string    `json:"n,omitempty"`
	Version   int32     `json:"v,omitempty"`
	// Log lines: Name is the task id, Item the fan-out item (-1 for none).
	Item    int32 `json:"x,omitempty"`
	Attempt int32 `json:"a,omitempty"`
	Seq     int64 `json:"s,omitempty"`
}

var errBadPageToken = errors.New("invalid page_token")

func encodeCursor(c cursor) string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCursor(token string) (cursor, bool, error) {
	if token == "" {
		return cursor{}, false, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return cursor{}, false, invalidArgument("%w", errBadPageToken)
	}
	var c cursor
	if err := json.Unmarshal(b, &c); err != nil {
		return cursor{}, false, invalidArgument("%w", errBadPageToken)
	}
	return c, true, nil
}
