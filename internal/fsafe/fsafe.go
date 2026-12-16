package fsafe

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func prefixes(path string) []string {
	clean := filepath.Clean(path)
	prefix := ""
	if filepath.IsAbs(clean) {
		prefix = string(filepath.Separator)
	}
	var out []string
	for _, part := range strings.Split(clean, string(filepath.Separator)) {
		if part == "" {
			continue
		}
		prefix = filepath.Join(prefix, part)
		out = append(out, prefix)
	}
	return out
}

func CheckPath(path string) error {
	for _, prefix := range prefixes(path) {
		fi, err := os.Lstat(prefix)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing to follow symlink: %s", prefix)
		}
	}
	return nil
}

func WriteFile(path string, data []byte, mode os.FileMode, uid, gid int) error {
	if err := CheckPath(path); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(mode); err != nil {
		f.Close()
		return err
	}
	if err := f.Chown(uid, gid); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func MkdirAll(dir string, uid, gid int) error {
	for _, prefix := range prefixes(dir) {
		fi, err := os.Lstat(prefix)
		if err == nil {
			if fi.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("refusing to follow symlink: %s", prefix)
			}
			if !fi.IsDir() {
				return fmt.Errorf("not a directory: %s", prefix)
			}
			continue
		}
		if !os.IsNotExist(err) {
			return err
		}
		if err := os.Mkdir(prefix, 0o755); err != nil {
			if !os.IsExist(err) {
				return err
			}
			fi, err := os.Lstat(prefix)
			if err != nil {
				return err
			}
			if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
				return fmt.Errorf("refusing unsafe path component: %s", prefix)
			}
			continue
		}
		if err := os.Chmod(prefix, 0o755); err != nil {
			return err
		}
		if err := os.Chown(prefix, uid, gid); err != nil {
			return err
		}
	}
	return nil
}

func RelContained(root, rel string) (string, error) {
	if filepath.IsAbs(rel) {
		return "", fmt.Errorf("absolute path not allowed: %q", rel)
	}
	clean := filepath.Clean(rel)
	for _, part := range strings.Split(clean, string(filepath.Separator)) {
		if part == ".." {
			return "", fmt.Errorf("path escapes root: %q", rel)
		}
	}
	return filepath.Join(root, clean), nil
}
