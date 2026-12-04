package store

import (
	"context"
	"errors"
	"testing"
)

func TestSettings(t *testing.T) {
	type kv struct{ key, value string }
	tests := []struct {
		name    string
		sets    []kv
		get     string
		want    string
		wantErr error
	}{
		{name: "missing key on empty table", get: "a", wantErr: ErrNotFound},
		{name: "set then get", sets: []kv{{"a", "1"}}, get: "a", want: "1"},
		{name: "other key stays missing", sets: []kv{{"a", "1"}}, get: "b", wantErr: ErrNotFound},
		{name: "overwrite keeps last value", sets: []kv{{"a", "1"}, {"a", "2"}}, get: "a", want: "2"},
		{name: "empty value is not missing", sets: []kv{{"a", ""}}, get: "a", want: ""},
		{name: "overwrite with empty value", sets: []kv{{"a", "1"}, {"a", ""}}, get: "a", want: ""},
		{name: "keys are case sensitive", sets: []kv{{"a", "1"}}, get: "A", wantErr: ErrNotFound},
		{name: "unicode value round trips", sets: []kv{{"name", "面板 ✓"}}, get: "name", want: "面板 ✓"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			s := NewSettings(newTestDB(t))
			for _, p := range tt.sets {
				if err := s.Set(ctx, p.key, p.value); err != nil {
					t.Fatalf("Set(%q): %v", p.key, err)
				}
			}
			got, err := s.Get(ctx, tt.get)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Get(%q) err = %v, want %v", tt.get, err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("Get(%q) = %q, want %q", tt.get, got, tt.want)
			}
		})
	}
}
