package requestid

import (
	"context"
	"strings"
	"testing"
)

func TestEnsure(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		incoming string
		keep     bool
	}{
		"kept":     {incoming: "abc", keep: true},
		"missing":  {incoming: ""},
		"too long": {incoming: strings.Repeat("x", maxLen+1)},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, id := Ensure(context.Background(), tt.incoming)
			if From(ctx) != id {
				t.Errorf("From = %q, want %q", From(ctx), id)
			}
			if tt.keep && id != tt.incoming {
				t.Errorf("id = %q, want %q", id, tt.incoming)
			}
			if !tt.keep && len(id) != 32 {
				t.Errorf("generated id = %q, want 32 hex chars", id)
			}
		})
	}
	if id := From(context.Background()); id != "" {
		t.Errorf("From without an ID = %q", id)
	}
}
