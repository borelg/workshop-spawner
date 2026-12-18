//go:build linux

package fsafe

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

const (
	atFDCWD      = -0x64
	atRemovedir  = 0x200
	openDirFlags = syscall.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_DIRECTORY | syscall.O_CLOEXEC
)

func closeFd(fd int) {
	if fd != atFDCWD {
		syscall.Close(fd)
	}
}

func unlinkat(dirfd int, name string, flags int) error {
	p, err := syscall.BytePtrFromString(name)
	if err != nil {
		return err
	}
	_, _, errno := syscall.Syscall(syscall.SYS_UNLINKAT, uintptr(dirfd), uintptr(unsafe.Pointer(p)), uintptr(flags))
	if errno != 0 {
		return errno
	}
	return nil
}

func walkStart(path string) (int, []string, error) {
	clean := filepath.Clean(path)
	var parts []string
	for _, p := range strings.Split(clean, string(filepath.Separator)) {
		if p != "" && p != "." {
			parts = append(parts, p)
		}
	}
	if filepath.IsAbs(clean) {
		fd, err := syscall.Open("/", openDirFlags, 0)
		if err != nil {
			return 0, nil, err
		}
		return fd, parts, nil
	}
	return atFDCWD, parts, nil
}

// walkDirs opens each directory component relative to its parent dirfd, refusing
// symlinks (O_NOFOLLOW). When create is true, missing components are created with
// mkdirat and chmod/chown on their own fd. Returns the deepest dirfd; caller closes.
func walkDirs(path string, create bool, mode os.FileMode, uid, gid int) (int, error) {
	fd, parts, err := walkStart(path)
	if err != nil {
		return 0, err
	}
	for _, name := range parts {
		next, err := syscall.Openat(fd, name, openDirFlags, 0)
		if err == nil {
			closeFd(fd)
			fd = next
			continue
		}
		if err == syscall.ELOOP || err == syscall.ENOTDIR {
			closeFd(fd)
			return 0, fmt.Errorf("refusing unsafe path component %q: %w", name, err)
		}
		if err != syscall.ENOENT || !create {
			closeFd(fd)
			return 0, err
		}
		created := false
		if mkErr := syscall.Mkdirat(fd, name, uint32(mode.Perm())); mkErr == nil {
			created = true
		} else if mkErr != syscall.EEXIST {
			closeFd(fd)
			return 0, mkErr
		}
		next, openErr := syscall.Openat(fd, name, openDirFlags, 0)
		if openErr != nil {
			closeFd(fd)
			return 0, openErr
		}
		if created {
			if chErr := syscall.Fchmod(next, uint32(mode.Perm())); chErr != nil {
				syscall.Close(next)
				closeFd(fd)
				return 0, chErr
			}
			if chErr := syscall.Fchown(next, uid, gid); chErr != nil {
				syscall.Close(next)
				closeFd(fd)
				return 0, chErr
			}
		}
		closeFd(fd)
		fd = next
	}
	return fd, nil
}

func CheckPath(path string) error {
	dirfd, err := walkDirs(filepath.Dir(path), false, 0, 0, 0)
	if err != nil {
		if err == syscall.ENOENT {
			return nil
		}
		return err
	}
	defer closeFd(dirfd)
	fd, err := syscall.Openat(dirfd, filepath.Base(path), syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		if err == syscall.ENOENT {
			return nil
		}
		return err
	}
	return syscall.Close(fd)
}

func WriteFile(path string, data []byte, mode os.FileMode, uid, gid int) error {
	dirfd, err := walkDirs(filepath.Dir(path), false, 0, uid, gid)
	if err != nil {
		return err
	}
	defer closeFd(dirfd)
	// No O_TRUNC at open: the target is vetted first, so a planted hardlink to
	// another file is refused before anything is truncated. O_NONBLOCK keeps a
	// planted FIFO from blocking the open; it is a no-op for regular files.
	fd, err := syscall.Openat(dirfd, filepath.Base(path), syscall.O_WRONLY|syscall.O_CREAT|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, uint32(mode.Perm()))
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(fd), filepath.Base(path))
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		f.Close()
		return err
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFREG {
		f.Close()
		return fmt.Errorf("refusing to write %q: not a regular file", path)
	}
	if st.Nlink > 1 {
		f.Close()
		return fmt.Errorf("refusing to write %q: file has %d hard links", path, st.Nlink)
	}
	if err := f.Truncate(0); err != nil {
		f.Close()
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
	fd, err := walkDirs(dir, true, 0o755, uid, gid)
	if err != nil {
		return err
	}
	closeFd(fd)
	return nil
}

func EnsureDirMode(dir string, mode os.FileMode, uid, gid int) error {
	fd, err := walkDirs(dir, true, 0o755, uid, gid)
	if err != nil {
		return err
	}
	defer closeFd(fd)
	if err := syscall.Fchmod(fd, uint32(mode.Perm())); err != nil {
		return err
	}
	return syscall.Fchown(fd, uid, gid)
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

// OpenParent walks the parent directories of path (which must exist and contain
// no symlinks) and returns the parent dirfd and final base name. Caller closes dirfd.
func OpenParent(path string) (int, string, error) {
	fd, err := walkDirs(filepath.Dir(path), false, 0, 0, 0)
	if err != nil {
		return 0, "", err
	}
	return fd, filepath.Base(path), nil
}

func ReadFile(path string) ([]byte, error) {
	dirfd, base, err := OpenParent(path)
	if err != nil {
		return nil, err
	}
	defer closeFd(dirfd)
	fd, err := syscall.Openat(dirfd, base, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), base)
	defer f.Close()
	return io.ReadAll(f)
}

func Remove(path string) error {
	dirfd, base, err := OpenParent(path)
	if err != nil {
		return err
	}
	defer closeFd(dirfd)
	return unlinkat(dirfd, base, 0)
}

func RemoveDir(path string) error {
	dirfd, base, err := OpenParent(path)
	if err != nil {
		return err
	}
	defer closeFd(dirfd)
	return unlinkat(dirfd, base, atRemovedir)
}

func ReadDirNames(path string) ([]string, error) {
	fd, err := walkDirs(path, false, 0, 0, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	return f.Readdirnames(-1)
}

func Rename(oldpath, newpath string) error {
	oldfd, oldbase, err := OpenParent(oldpath)
	if err != nil {
		return err
	}
	defer closeFd(oldfd)
	newfd, newbase, err := OpenParent(newpath)
	if err != nil {
		return err
	}
	defer closeFd(newfd)
	return syscall.Renameat(oldfd, oldbase, newfd, newbase)
}
