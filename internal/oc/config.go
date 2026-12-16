package oc

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"workshop-spawner/internal/fsafe"
)

const MaskSentinel = "********"

type Store struct {
	Dir string
	UID int
	GID int
}

func NewStore(dir string, uid, gid int) *Store {
	return &Store{Dir: dir, UID: uid, GID: gid}
}

func (s *Store) Path() string {
	return filepath.Join(s.Dir, "opencode.json")
}

func (s *Store) EnsureDir() error {
	if err := fsafe.MkdirAll(s.Dir, s.UID, s.GID); err != nil {
		return err
	}
	if err := os.Chmod(s.Dir, 0o700); err != nil {
		return err
	}
	return os.Chown(s.Dir, s.UID, s.GID)
}

func (s *Store) Load() ([]byte, error) {
	return os.ReadFile(s.Path())
}

func (s *Store) Exists() bool {
	_, err := os.Stat(s.Path())
	return err == nil
}

func Validate(raw []byte) error {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("invalid JSON: %w", err)
	}
	if doc == nil {
		return fmt.Errorf("config must be a JSON object")
	}
	if providers, ok := doc["provider"]; ok {
		if _, ok := providers.(map[string]any); !ok {
			return fmt.Errorf("\"provider\" must be an object")
		}
	}
	return nil
}

func (s *Store) Save(raw []byte) error {
	if err := Validate(raw); err != nil {
		return err
	}
	if err := s.EnsureDir(); err != nil {
		return err
	}
	if err := fsafe.CheckPath(s.Path()); err != nil {
		return err
	}
	if old, err := s.Load(); err == nil {
		if err := fsafe.WriteFile(s.Path()+".bak", old, 0o600, s.UID, s.GID); err != nil {
			return err
		}
	}
	tmp := s.Path() + ".tmp"
	if err := fsafe.WriteFile(tmp, raw, 0o600, s.UID, s.GID); err != nil {
		return err
	}
	return os.Rename(tmp, s.Path())
}

func maskWalk(v any) {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			if k == "apiKey" {
				if str, ok := val.(string); ok && str != "" {
					t[k] = MaskSentinel
				}
				continue
			}
			maskWalk(val)
		}
	case []any:
		for _, item := range t {
			maskWalk(item)
		}
	}
}

func Mask(raw []byte) ([]byte, error) {
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	maskWalk(doc)
	return json.MarshalIndent(doc, "", "  ")
}

func restoreWalk(newDoc, oldDoc any) {
	nm, ok := newDoc.(map[string]any)
	if !ok {
		return
	}
	om, _ := oldDoc.(map[string]any)
	for k, val := range nm {
		if k == "apiKey" {
			if str, ok := val.(string); ok && str == MaskSentinel && om != nil {
				if oldVal, ok := om[k]; ok {
					nm[k] = oldVal
				}
			}
			continue
		}
		var oldVal any
		if om != nil {
			oldVal = om[k]
		}
		restoreWalk(val, oldVal)
	}
}

func RestoreSentinels(newRaw, oldRaw []byte) ([]byte, error) {
	var newDoc, oldDoc any
	if err := json.Unmarshal(newRaw, &newDoc); err != nil {
		return nil, err
	}
	if len(oldRaw) > 0 {
		if err := json.Unmarshal(oldRaw, &oldDoc); err != nil {
			oldDoc = nil
		}
	}
	restoreWalk(newDoc, oldDoc)
	return json.MarshalIndent(newDoc, "", "  ")
}
