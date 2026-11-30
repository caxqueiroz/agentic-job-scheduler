package api

import "testing"

func TestRollUp(t *testing.T) {
	tests := []struct {
		name string
		in   []string
		want string
	}{
		{"empty", nil, ""},
		{"all succeeded", []string{"succeeded", "succeeded"}, "succeeded"},
		{"running beats failed", []string{"failed", "running", "succeeded"}, "running"},
		{"pending beats failed", []string{"failed", "pending"}, "pending"},
		{"waiting beats failed", []string{"failed", "waiting"}, "waiting"},
		{"failed beats cancelled", []string{"cancelled", "failed", "succeeded"}, "failed"},
		{"cancelled beats succeeded", []string{"succeeded", "cancelled"}, "cancelled"},
		{"succeeded beats skipped", []string{"skipped", "succeeded"}, "succeeded"},
		{"all skipped", []string{"skipped", "skipped"}, "skipped"},
		{"single", []string{"failed"}, "failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := rollUp(tt.in); got != tt.want {
				t.Errorf("rollUp(%v) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
