package server_test

// Independent T1 verification probes (tester-written, spec-driven).
// Spec: docs/squad/plans/2026-12-16-spawner-hardening-refresh.md Task T1.
// These exercise the real HTTP handler over TCP via newTestEnv; no mocks of
// the security middleware itself.

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"

	"workshop-spawner/internal/config"
)

// edgeReq issues a request with an explicit Host override (empty = keep the
// dial target's host) and arbitrary headers, returning status + full body.
func edgeReq(t *testing.T, env *testEnv, method, path, host, body string, hdr map[string]string) (*http.Response, string) {
	t.Helper()
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, env.http.URL+path, rdr)
	if err != nil {
		t.Fatal(err)
	}
	if host != "" {
		req.Host = host
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rsp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(rsp.Body)
	rsp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	return rsp, string(b)
}

// edgeRaw writes a hand-built HTTP request over TCP so header shapes the Go
// client API cannot express (empty/absent Host) reach the server verbatim.
func edgeRaw(t *testing.T, env *testEnv, raw string) (*http.Response, string) {
	t.Helper()
	conn, err := net.Dial("tcp", env.http.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte(raw)); err != nil {
		t.Fatal(err)
	}
	rsp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("read response to %q: %v", raw, err)
	}
	b, err := io.ReadAll(rsp.Body)
	rsp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	return rsp, string(b)
}

// Probe 1: DNS-rebinding simulation. A fully credentialed request (session
// cookie + CSRF header + bearer) must still die on a non-allowlisted Host,
// for both reads and mutations. Loopback spellings that are allowed must work.
func TestEdgeHostRebindingMatrix(t *testing.T) {
	env := newTestEnv(t, func(c *config.Config) { c.AuthToken = "secret" })
	port := fmt.Sprint(env.cfg.Port)
	creds := map[string]string{
		"Authorization": "Bearer secret",
		"X-CSRF-Token":  env.csrf,
		"Cookie":        "csrf_token=" + env.csrf,
	}
	cases := []struct {
		host      string
		get, post int
	}{
		{"evil.com", 403, 403},
		{"127.0.0.1.evil.com", 403, 403},
		{"localhost.evil.com", 403, 403},
		{"LOCALHOST:" + port, 200, 200},
		{"localhost.", 403, 403},
		{"localhost.:" + port, 403, 403},
		{"[::1]:" + port, 200, 200},
		{"127.0.0.1:" + fmt.Sprint(env.cfg.Port+1), 403, 403},
		{"127.0.0.1:1", 403, 403},
		{"0.0.0.0:" + port, 403, 403},
		{"127.0.0.2:" + port, 403, 403},
	}
	for _, tc := range cases {
		rsp, body := edgeReq(t, env, "GET", "/api/snapshot", tc.host, "", creds)
		if rsp.StatusCode != tc.get {
			t.Errorf("GET /api/snapshot Host %q: got %d, want %d (body %s)", tc.host, rsp.StatusCode, tc.get, body)
		}
		rsp, body = edgeReq(t, env, "POST", "/api/refresh", tc.host, "{}", creds)
		if rsp.StatusCode != tc.post {
			t.Errorf("POST /api/refresh Host %q: got %d, want %d (body %s)", tc.host, rsp.StatusCode, tc.post, body)
		}
	}
}

// Probe 1b: empty Host must never be served. Covers both an HTTP/1.1 request
// with an empty Host value and an HTTP/1.0 request with no Host header at all.
func TestEdgeEmptyHostRejected(t *testing.T) {
	env := newTestEnv(t, nil)
	rsp, body := edgeRaw(t, env, "GET /api/snapshot HTTP/1.1\r\nHost: \r\nConnection: close\r\n\r\n")
	if rsp.StatusCode != 403 {
		t.Fatalf("HTTP/1.1 empty Host: got %d, want 403 (body %s)", rsp.StatusCode, body)
	}
	rsp, body = edgeRaw(t, env, "GET /api/snapshot HTTP/1.0\r\nConnection: close\r\n\r\n")
	if rsp.StatusCode != 403 {
		t.Fatalf("HTTP/1.0 absent Host: got %d, want 403 (body %s)", rsp.StatusCode, body)
	}
}

// Probe 2: Origin on mutating requests must equal "http://"+Host exactly.
// Also pins scope: GET is exempt, PUT is covered.
func TestEdgeOriginExactMatchMatrix(t *testing.T) {
	env := newTestEnv(t, func(c *config.Config) { c.AuthToken = "secret" })
	port := fmt.Sprint(env.cfg.Port)
	host := "127.0.0.1:" + port
	post := func(host, origin string) int {
		t.Helper()
		hdr := map[string]string{
			"Authorization": "Bearer secret",
			"X-CSRF-Token":  env.csrf,
		}
		if origin != "" {
			hdr["Origin"] = origin
		}
		rsp, _ := edgeReq(t, env, "POST", "/api/refresh", host, "{}", hdr)
		return rsp.StatusCode
	}
	for _, origin := range []string{
		"http://evil.com",
		"null",
		"https://127.0.0.1:" + port,      // scheme mismatch
		"http://localhost:" + port,       // hostname mismatch vs Host 127.0.0.1
		"http://127.0.0.1:" + port + "/", // trailing slash
		"http://127.0.0.1:" + port + ".evil.com",
		"http://evil.com@127.0.0.1:" + port, // userinfo trick
	} {
		if code := post(host, origin); code != 403 {
			t.Errorf("POST Origin %q (Host %s): got %d, want 403", origin, host, code)
		}
	}
	if code := post(host, "http://"+host); code != 200 {
		t.Errorf("exact Origin http://%s: got %d, want 200", host, code)
	}
	if code := post(host, ""); code != 200 {
		t.Errorf("absent Origin: got %d, want 200", code)
	}
	if code := post("localhost:"+port, "http://localhost:"+port); code != 200 {
		t.Errorf("localhost Host+Origin exact: got %d, want 200", code)
	}
	// Non-mutating GET with hostile Origin is still allowed (spec: mutating only).
	rsp, _ := edgeReq(t, env, "GET", "/api/snapshot", host, "", map[string]string{
		"Authorization": "Bearer secret",
		"Origin":        "http://evil.com",
	})
	if rsp.StatusCode != 200 {
		t.Errorf("GET with evil Origin: got %d, want 200 (Origin gate is mutating-only)", rsp.StatusCode)
	}
	// PUT is mutating and must be gated too (rejected before any settings change).
	rsp, _ = edgeReq(t, env, "PUT", "/api/settings", host, `{"refresh-interval":"5s"}`, map[string]string{
		"Authorization": "Bearer secret",
		"X-CSRF-Token":  env.csrf,
		"Origin":        "http://evil.com",
	})
	if rsp.StatusCode != 403 {
		t.Errorf("PUT with evil Origin: got %d, want 403", rsp.StatusCode)
	}
}

// Probe 3: page cookie flags, meta/cookie equality, and a full mutation flow
// using only the meta-derived token (the browser-visible channel).
func TestEdgeCSRFMetaCookieFlow(t *testing.T) {
	env := newTestEnv(t, nil)
	rsp, body := edgeReq(t, env, "GET", "/", "", "", nil)
	if rsp.StatusCode != 200 {
		t.Fatalf("GET /: got %d, want 200", rsp.StatusCode)
	}
	var cookie *http.Cookie
	for _, c := range rsp.Cookies() {
		if c.Name == "csrf_token" {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatal("GET / set no csrf_token cookie")
	}
	if !cookie.HttpOnly {
		t.Error("csrf cookie missing HttpOnly")
	}
	if cookie.SameSite != http.SameSiteStrictMode {
		t.Errorf("csrf cookie SameSite = %v, want Strict", cookie.SameSite)
	}
	if cookie.Path != "/" {
		t.Errorf("csrf cookie Path = %q, want /", cookie.Path)
	}
	m := regexp.MustCompile(`<meta name="csrf-token" content="([^"]*)">`).FindStringSubmatch(body)
	if m == nil {
		t.Fatal("page has no <meta name=\"csrf-token\"> tag")
	}
	meta := m[1]
	if meta == "" {
		t.Fatal("csrf meta content is empty")
	}
	if meta != cookie.Value {
		t.Fatalf("meta csrf %q != cookie csrf %q", meta, cookie.Value)
	}
	// Mutation with the meta-derived token succeeds.
	rsp, _ = edgeReq(t, env, "POST", "/api/refresh", "", "{}", map[string]string{
		"X-CSRF-Token": meta,
		"Cookie":       "csrf_token=" + cookie.Value,
	})
	if rsp.StatusCode != 200 {
		t.Fatalf("POST with meta-derived CSRF: got %d, want 200", rsp.StatusCode)
	}
	// One flipped hex character must be rejected.
	last := meta[len(meta)-1]
	flipped := byte('0')
	if last == '0' {
		flipped = '1'
	}
	bad := meta[:len(meta)-1] + string(flipped)
	rsp, _ = edgeReq(t, env, "POST", "/api/refresh", "", "{}", map[string]string{"X-CSRF-Token": bad})
	if rsp.StatusCode != 403 {
		t.Errorf("POST with tampered meta CSRF: got %d, want 403", rsp.StatusCode)
	}
	// Cookie alone (no header) must not authenticate a mutation.
	rsp, _ = edgeReq(t, env, "POST", "/api/refresh", "", "{}", map[string]string{
		"Cookie": "csrf_token=" + cookie.Value,
	})
	if rsp.StatusCode != 403 {
		t.Errorf("POST with cookie but no X-CSRF-Token: got %d, want 403", rsp.StatusCode)
	}
	// Empty header must not pass the constant-time compare.
	rsp, _ = edgeReq(t, env, "POST", "/api/refresh", "", "{}", map[string]string{"X-CSRF-Token": ""})
	if rsp.StatusCode != 403 {
		t.Errorf("POST with empty X-CSRF-Token: got %d, want 403", rsp.StatusCode)
	}
}

// Probe 4: ?token= fallback is gone; Authorization Bearer still works.
func TestEdgeQueryTokenNoLongerAuthenticates(t *testing.T) {
	env := newTestEnv(t, func(c *config.Config) { c.AuthToken = "secret" })
	rsp, _ := edgeReq(t, env, "GET", "/api/snapshot?token=secret", "", "", nil)
	if rsp.StatusCode != 401 {
		t.Errorf("valid bearer in ?token=: got %d, want 401", rsp.StatusCode)
	}
	rsp, _ = edgeReq(t, env, "GET", "/?token=secret", "", "", nil)
	if rsp.StatusCode != 401 {
		t.Errorf("page with ?token=: got %d, want 401", rsp.StatusCode)
	}
	rsp, _ = edgeReq(t, env, "GET", "/api/snapshot", "", "", map[string]string{"Authorization": "Bearer secret"})
	if rsp.StatusCode != 200 {
		t.Errorf("Authorization Bearer: got %d, want 200", rsp.StatusCode)
	}
	// Query token is ignored entirely when a valid bearer is present.
	rsp, _ = edgeReq(t, env, "GET", "/api/snapshot?token=wrong", "", "", map[string]string{"Authorization": "Bearer secret"})
	if rsp.StatusCode != 200 {
		t.Errorf("Bearer + junk ?token=: got %d, want 200", rsp.StatusCode)
	}
}

// Probe 5: the Host gate covers unauthenticated surfaces too.
func TestEdgeHealthzStaticHostGate(t *testing.T) {
	env := newTestEnv(t, nil)
	for _, path := range []string{"/healthz", "/static/app.js"} {
		rsp, body := edgeReq(t, env, "GET", path, "evil.com", "", nil)
		if rsp.StatusCode != 403 {
			t.Errorf("GET %s Host evil.com: got %d, want 403 (body %s)", path, rsp.StatusCode, body)
		}
		rsp, _ = edgeReq(t, env, "GET", path, "", "", nil)
		if rsp.StatusCode != 200 {
			t.Errorf("GET %s with proper Host: got %d, want 200", path, rsp.StatusCode)
		}
	}
}

// Probe 6: static pin on the shipped JS — csrf() must read the meta tag and
// no document.cookie read may remain anywhere in app.js.
func TestEdgeAppJSReadsMetaNotCookie(t *testing.T) {
	b, err := os.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	if strings.Contains(src, "document.cookie") {
		t.Error("app.js still contains a document.cookie read")
	}
	if !strings.Contains(src, `document.querySelector('meta[name="csrf-token"]')`) {
		t.Error("app.js does not read the csrf-token meta tag")
	}
}
