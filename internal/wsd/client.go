package wsd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type APIError struct {
	Kind       string `json:"kind"`
	Message    string `json:"message"`
	Value      any    `json:"value,omitempty"`
	StatusCode int    `json:"-"`
}

func (e *APIError) Error() string {
	if e.Kind != "" {
		return fmt.Sprintf("%s: %s", e.Kind, e.Message)
	}
	return e.Message
}

type SocketNotFoundError struct {
	Path string
}

func (e *SocketNotFoundError) Error() string {
	return fmt.Sprintf("workshopd socket %q not found (is workshop installed and workshopd running?)", e.Path)
}

type envelope struct {
	Type       string          `json:"type"`
	Status     string          `json:"status"`
	StatusCode int             `json:"status-code"`
	Result     json.RawMessage `json:"result"`
	Change     string          `json:"change"`
}

type Client struct {
	socketPath string
	baseURL    string
	http       *http.Client
	timeout    time.Duration
}

func New(socketPath string) *Client {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			if _, err := os.Stat(socketPath); errors.Is(err, os.ErrNotExist) {
				return nil, &SocketNotFoundError{Path: socketPath}
			}
			var d net.Dialer
			return d.DialContext(ctx, "unix", socketPath)
		},
		MaxIdleConns:    4,
		IdleConnTimeout: 30 * time.Second,
	}
	return &Client{
		socketPath: socketPath,
		baseURL:    "http://localhost",
		http:       &http.Client{Transport: transport},
		timeout:    30 * time.Second,
	}
}

func NewWithBaseURL(baseURL string) *Client {
	return &Client{
		baseURL: baseURL,
		http:    &http.Client{},
		timeout: 30 * time.Second,
	}
}

func (c *Client) SocketPath() string {
	return c.socketPath
}

// SetTimeout overrides the per-request timeout; zero restores the 30s default.
func (c *Client) SetTimeout(d time.Duration) {
	c.timeout = d
}

func (c *Client) requestTimeout() time.Duration {
	if c.timeout > 0 {
		return c.timeout
	}
	return 30 * time.Second
}

func (c *Client) raw(ctx context.Context, method, urlpath string, query url.Values, body io.Reader) (*http.Response, error) {
	// urlpath arrives with escaped segments; concatenating (instead of
	// path.Join) keeps them from being collapsed into a different endpoint.
	u, err := url.Parse(strings.TrimSuffix(c.baseURL, "/") + urlpath)
	if err != nil {
		return nil, err
	}
	u.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("User-Agent", "workshop-spawner")
	return c.http.Do(req)
}

func decodeEnvelope(rsp *http.Response) (*envelope, error) {
	defer rsp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(rsp.Body, 32<<20))
	if err != nil {
		return nil, fmt.Errorf("cannot read workshopd response: %w", err)
	}
	var env envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("cannot decode workshopd response (HTTP %d): %w", rsp.StatusCode, err)
	}
	if env.Type == "error" {
		var apiErr APIError
		if err := json.Unmarshal(env.Result, &apiErr); err != nil || apiErr.Message == "" {
			return nil, fmt.Errorf("workshopd error (HTTP %d): %s", rsp.StatusCode, env.Status)
		}
		apiErr.StatusCode = env.StatusCode
		return nil, &apiErr
	}
	if rsp.StatusCode >= 400 {
		return nil, fmt.Errorf("workshopd HTTP %d: %s", rsp.StatusCode, env.Status)
	}
	return &env, nil
}

func (c *Client) doSync(ctx context.Context, method, urlpath string, query url.Values, body any, out any) error {
	ctx, cancel := context.WithTimeout(ctx, c.requestTimeout())
	defer cancel()
	return c.doSyncCtx(ctx, method, urlpath, query, body, out)
}

func (c *Client) doSyncCtx(ctx context.Context, method, urlpath string, query url.Values, body any, out any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	rsp, err := c.raw(ctx, method, urlpath, query, reader)
	if err != nil {
		return fmt.Errorf("cannot communicate with workshopd: %w", err)
	}
	env, err := decodeEnvelope(rsp)
	if err != nil {
		return err
	}
	if env.Type != "sync" {
		return fmt.Errorf("expected sync response from %s, got %q", urlpath, env.Type)
	}
	if out != nil && len(env.Result) > 0 {
		if err := json.Unmarshal(env.Result, out); err != nil {
			return fmt.Errorf("cannot unmarshal result of %s: %w", urlpath, err)
		}
	}
	return nil
}

func (c *Client) doAsync(ctx context.Context, method, urlpath string, query url.Values, body any) (json.RawMessage, string, error) {
	ctx, cancel := context.WithTimeout(ctx, c.requestTimeout())
	defer cancel()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, "", err
		}
		reader = bytes.NewReader(data)
	}
	rsp, err := c.raw(ctx, method, urlpath, query, reader)
	if err != nil {
		return nil, "", fmt.Errorf("cannot communicate with workshopd: %w", err)
	}
	env, err := decodeEnvelope(rsp)
	if err != nil {
		return nil, "", err
	}
	if env.Type != "async" {
		return nil, "", fmt.Errorf("expected async response from %s, got %q", urlpath, env.Type)
	}
	if env.Change == "" {
		return nil, "", fmt.Errorf("async response from %s without change reference", urlpath)
	}
	return env.Result, env.Change, nil
}

func (c *Client) SysInfo(ctx context.Context) (*SysInfo, error) {
	var info SysInfo
	if err := c.doSync(ctx, "GET", "/v1/system-info", nil, nil, &info); err != nil {
		return nil, err
	}
	return &info, nil
}
