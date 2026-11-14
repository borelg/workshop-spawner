package oc

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

type Npm struct {
	registry string
	client   *http.Client
	ttl      time.Duration
	mu       sync.Mutex
	cached   string
	at       time.Time
}

func NewNpm(registry string, ttl time.Duration) *Npm {
	return &Npm{
		registry: registry,
		client:   &http.Client{Timeout: 15 * time.Second},
		ttl:      ttl,
	}
}

func (n *Npm) Latest(ctx context.Context) (string, error) {
	n.mu.Lock()
	if n.cached != "" && time.Since(n.at) < n.ttl {
		v := n.cached
		n.mu.Unlock()
		return v, nil
	}
	n.mu.Unlock()

	req, err := http.NewRequestWithContext(ctx, "GET", n.registry+"/opencode-ai/latest", nil)
	if err != nil {
		return "", err
	}
	rsp, err := n.client.Do(req)
	if err != nil {
		return n.stale()
	}
	defer rsp.Body.Close()
	if rsp.StatusCode != 200 {
		return n.stale()
	}
	data, err := io.ReadAll(io.LimitReader(rsp.Body, 1<<20))
	if err != nil {
		return n.stale()
	}
	var doc struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(data, &doc); err != nil || doc.Version == "" {
		return n.stale()
	}
	n.mu.Lock()
	n.cached = doc.Version
	n.at = time.Now()
	n.mu.Unlock()
	return doc.Version, nil
}

func (n *Npm) stale() (string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.cached != "" {
		return n.cached, nil
	}
	return "", fmt.Errorf("cannot determine latest opencode version from %s", n.registry)
}
