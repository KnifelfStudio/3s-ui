package hostname

import (
	"strings"
	"testing"
)

func TestValid(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{"example.com", true},
		{"a-b.example.com", true},
		{"localhost", true},
		{"1.2.3.4", true},
		{"::1", true},
		{"2001:db8::1", true},
		{"", false},
		{"a.com:443", false},
		{"https://a.com", false},
		{" a.com", false},
		{"-a.com", false},
		{"a-.com", false},
		{"a..com", false},
		{"a.com.", false},
		{"例子.com", false},
		{strings.Repeat("a", 64) + ".com", false},
		{strings.Repeat("a.", 130) + "com", false},
	}
	for _, tt := range tests {
		if got := Valid(tt.in); got != tt.want {
			t.Errorf("Valid(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}
