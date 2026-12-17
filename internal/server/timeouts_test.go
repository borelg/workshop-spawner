package server

import (
	"testing"
	"time"

	"workshop-spawner/internal/config"
)

func TestHTTPServerTimeouts(t *testing.T) {
	s, err := New(config.Config{Port: 8484}, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := s.httpServer()
	for _, tc := range []struct {
		name string
		got  time.Duration
		want time.Duration
	}{
		{"ReadHeaderTimeout", srv.ReadHeaderTimeout, 10 * time.Second},
		{"ReadTimeout", srv.ReadTimeout, 15 * time.Second},
		{"WriteTimeout", srv.WriteTimeout, 120 * time.Second},
		{"IdleTimeout", srv.IdleTimeout, 120 * time.Second},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %v, want %v", tc.name, tc.got, tc.want)
		}
	}
}
