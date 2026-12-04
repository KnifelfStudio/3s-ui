package app

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestTurnstilePrerequisites(t *testing.T) {
	tests := []struct {
		name      string
		httpsOn   bool
		publicURL string
		want      []string
	}{
		{"all set", true, "https://panel.example.com", nil},
		{"all set with port", true, "https://panel.example.com:9527", nil},
		{"nothing set", false, "", []string{"panel_https", "public_url"}},
		{"https only", true, "", []string{"public_url"}},
		{"domain only", false, "https://panel.example.com", []string{"panel_https"}},
		{"ip is not a domain", true, "https://203.0.113.7:9527", []string{"public_url"}},
		{"ipv6 is not a domain", true, "https://[2001:db8::1]", []string{"public_url"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			missing := turnstilePrerequisites(
				func(context.Context) (bool, error) { return tt.httpsOn, nil },
				func(context.Context) (string, error) { return tt.publicURL, nil },
			)
			got, err := missing(context.Background())
			if err != nil || !slices.Equal(got, tt.want) {
				t.Errorf("missing = %v, %v; want %v", got, err, tt.want)
			}
		})
	}
	boom := errors.New("boom")
	_, err := turnstilePrerequisites(func(context.Context) (bool, error) { return false, boom }, nil)(context.Background())
	if !errors.Is(err, boom) {
		t.Errorf("error = %v, want it to pass through", err)
	}
}
