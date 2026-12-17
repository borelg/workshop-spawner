package server_test

// Independent tester probes for T4 fix round 1 (0d236ca):
//   - PUT of N valid keys must be ONE snapctl `set` transaction carrying
//     every pair (asserted via the raw-argv log from fakeSnapctlMode, not
//     the persisted-state log, so per-key call loops cannot hide).
//   - snapctl failure => 500, zero pairs persisted, live GET readback
//     unchanged.
//   - npm-registry host requirement: "http://" and "https:/x" rejected.
//     The per-key error map surface for npm-registry is
//     config.ValidateSettings (SettingsErrors): npm-registry is NOT in the
//     PUT allowlist (pre-existing design since 053acfb), so PUT rejects it
//     with a plain "not editable" 400 before validation runs. Both layers
//     are pinned below.

import (
	"fmt"
	"strings"
	"testing"

	"workshop-spawner/internal/config"
)

func TestEdge2PutSettingsThreeKeysOneTransaction(t *testing.T) {
	state, raw := fakeSnapctlMode(t, false)
	env := newTestEnv(t, func(c *config.Config) { c.GitEnabled = true; c.LXDEnabled = true })
	body := `{"refresh-interval":"10s","git-enabled":"false","lxd-enabled":"false"}`
	rsp, data := env.do(t, "PUT", "/api/settings", body, false)
	if rsp.StatusCode != 200 || data["ok"] != true {
		t.Fatalf("3 valid keys: got %d %v, want 200 ok=true", rsp.StatusCode, data)
	}
	if data["restartRequired"] != true {
		t.Fatalf("want restartRequired=true: %v", data)
	}
	calls := snapctlCalls(t, raw)
	if len(calls) != 1 {
		t.Fatalf("want exactly ONE snapctl invocation for 3 keys, got %d: %v", len(calls), calls)
	}
	if calls[0] != "set git-enabled=false lxd-enabled=false refresh-interval=10s" {
		t.Fatalf("single call must carry all 3 pairs (sorted), got: %q", calls[0])
	}
	persisted := snapctlCalls(t, state)
	if len(persisted) != 3 {
		t.Fatalf("want all 3 pairs persisted, got %v", persisted)
	}
}

func TestEdge2PutSettingsSnapctlFailureAtomicReadback(t *testing.T) {
	state, raw := fakeSnapctlMode(t, true)
	env := newTestEnv(t, func(c *config.Config) { c.GitEnabled = true; c.LXDEnabled = true })
	body := `{"refresh-interval":"10s","git-enabled":"false","lxd-enabled":"false"}`
	rsp, data := env.do(t, "PUT", "/api/settings", body, false)
	if rsp.StatusCode != 500 {
		t.Fatalf("snapctl failure: got %d, want 500: %v", rsp.StatusCode, data)
	}
	msg, _ := data["error"].(string)
	for _, k := range []string{"git-enabled", "lxd-enabled", "refresh-interval"} {
		if !strings.Contains(msg, k) {
			t.Fatalf("500 error must name failed key %q: %v", k, data)
		}
	}
	calls := snapctlCalls(t, raw)
	if len(calls) != 1 {
		t.Fatalf("want exactly one batched attempt (no per-key writes), got %d: %v", len(calls), calls)
	}
	for _, pair := range []string{"git-enabled=false", "lxd-enabled=false", "refresh-interval=10s"} {
		if !strings.Contains(calls[0], pair) {
			t.Fatalf("failed attempt must still carry every pair, missing %q: %q", pair, calls[0])
		}
	}
	if persisted := snapctlCalls(t, state); len(persisted) != 0 {
		t.Fatalf("zero pairs may persist on transaction failure, got %v", persisted)
	}
	rsp2, data2 := env.do(t, "GET", "/api/settings", "", false)
	if rsp2.StatusCode != 200 {
		t.Fatalf("GET settings: %d", rsp2.StatusCode)
	}
	settings := data2["settings"].(map[string]any)
	if settings["refreshInterval"] != "5s" || settings["gitEnabled"] != true || settings["lxdEnabled"] != true {
		t.Fatalf("live settings changed despite failed transaction: %v", settings)
	}
}

func TestEdge2NPMRegistryHostRequiredPerKeyMap(t *testing.T) {
	for _, v := range []string{"http://", "https:/x"} {
		err := config.ValidateSettings(map[string]string{"npm-registry": v})
		if err == nil {
			t.Fatalf("npm-registry=%q accepted, want per-key rejection", v)
		}
		errs, ok := err.(config.SettingsErrors)
		if !ok {
			t.Fatalf("npm-registry=%q: want SettingsErrors per-key map, got %T: %v", v, err, err)
		}
		if errs["npm-registry"] == "" {
			t.Fatalf("npm-registry=%q: missing per-key entry: %v", v, errs)
		}
		if len(errs) != 1 {
			t.Fatalf("npm-registry=%q: unexpected extra keys in map: %v", v, errs)
		}
	}
	// Control: a URL with a real host must still be accepted.
	if err := config.ValidateSettings(map[string]string{"npm-registry": "http://localhost:4873"}); err != nil {
		t.Fatalf("valid registry over-rejected: %v", err)
	}
}

func TestEdge2NPMRegistryPutRejectedNothingApplied(t *testing.T) {
	log := fakeSnapctl(t)
	env := newTestEnv(t, nil)
	for _, v := range []string{"http://", "https:/x"} {
		body := fmt.Sprintf(`{"npm-registry":%q}`, v)
		rsp, data := env.do(t, "PUT", "/api/settings", body, false)
		if rsp.StatusCode != 400 || data["ok"] != false {
			t.Fatalf("npm-registry=%q: got %d %v, want 400 ok=false", v, rsp.StatusCode, data)
		}
		msg, _ := data["error"].(string)
		if !strings.Contains(msg, "npm-registry") {
			t.Fatalf("npm-registry=%q: error must name the key: %v", v, data)
		}
	}
	// Mixed body: a bad registry alongside a valid key must still apply
	// nothing (allowlist rejection is whole-body, pre-validation).
	rsp, data := env.do(t, "PUT", "/api/settings", `{"npm-registry":"http://","git-enabled":"false"}`, false)
	if rsp.StatusCode != 400 || data["ok"] != false {
		t.Fatalf("mixed body: got %d %v, want 400 ok=false", rsp.StatusCode, data)
	}
	if calls := snapctlCalls(t, log); len(calls) != 0 {
		t.Fatalf("rejected bodies applied keys: %v", calls)
	}
}
