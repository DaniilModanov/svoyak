package main

import "testing"

func TestDisplayURL(t *testing.T) {
	t.Parallel()
	const local = "http://localhost:8080"
	tests := []struct {
		addr string
		want string
	}{
		{":8080", local},
		{"0.0.0.0:8080", local},
		{"[::]:8080", local},
		{"127.0.0.1:18089", "http://127.0.0.1:18089"},
		{"192.168.1.5:9000", "http://192.168.1.5:9000"},
		{"[::1]:9000", "http://[::1]:9000"},
		{"example.local:80", "http://example.local:80"},
	}
	for _, tt := range tests {
		if got := displayURL(fakeAddr(tt.addr)); got != tt.want {
			t.Errorf("displayURL(%q) = %q, want %q", tt.addr, got, tt.want)
		}
	}
}

type fakeAddr string

func (fakeAddr) Network() string  { return "tcp" }
func (a fakeAddr) String() string { return string(a) }
