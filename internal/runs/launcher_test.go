package runs

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"go.temporal.io/api/serviceerror"
)

func TestClassifyStartError(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		rejected bool
	}{
		{"invalid argument", serviceerror.NewInvalidArgument("bad"), true},
		{"namespace not found", serviceerror.NewNamespaceNotFound("ns"), true},
		{"permission denied", serviceerror.NewPermissionDenied("no", ""), true},
		{"failed precondition", serviceerror.NewFailedPrecondition("no"), true},
		{"wrapped invalid argument", fmt.Errorf("x: %w", serviceerror.NewInvalidArgument("bad")), true},
		{"unavailable", serviceerror.NewUnavailable("down"), false},
		{"deadline", context.DeadlineExceeded, false},
		{"canceled", context.Canceled, false},
		{"resource exhausted", serviceerror.NewResourceExhausted(0, "slow down"), false},
		{"other", errors.New("boom"), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ClassifyStartError(tt.err)
			if errors.Is(got, ErrRejected) != tt.rejected {
				t.Fatalf("rejected = %v, want %v (%v)", !tt.rejected, tt.rejected, got)
			}
			if !errors.Is(got, tt.err) {
				t.Fatal("original error not wrapped")
			}
		})
	}
}
