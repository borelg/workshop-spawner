package wsdproxy

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

func Start(ctx context.Context, uid, gid int, groups []uint32, target string) (string, func(), error) {
	dir, err := os.MkdirTemp("", "workshop-spawner-proxy-")
	if err != nil {
		return "", nil, err
	}
	if err := os.Chown(dir, uid, gid); err != nil {
		os.RemoveAll(dir)
		return "", nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		os.RemoveAll(dir)
		return "", nil, err
	}
	listen := filepath.Join(dir, "wsd.sock")
	self, err := os.Executable()
	if err != nil {
		os.RemoveAll(dir)
		return "", nil, err
	}

	newCmd := func() *exec.Cmd {
		cmd := exec.Command(self, "wsd-proxy", listen, target)
		if os.Getuid() != uid || os.Getgid() != gid {
			cmd.SysProcAttr = &syscall.SysProcAttr{
				Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid), Groups: groups},
			}
		}
		cmd.Stdout = os.Stderr
		cmd.Stderr = os.Stderr
		return cmd
	}

	cmd := newCmd()
	if err := cmd.Start(); err != nil {
		os.RemoveAll(dir)
		return "", nil, fmt.Errorf("cannot start workshopd proxy: %w", err)
	}
	if err := waitForSocket(listen, 5*time.Second); err != nil {
		cmd.Process.Kill()
		os.RemoveAll(dir)
		return "", nil, err
	}

	var stopOnce sync.Once
	stopped := make(chan struct{})
	go func() {
		for {
			err := cmd.Wait()
			select {
			case <-stopped:
				return
			case <-ctx.Done():
				return
			default:
			}
			log.Printf("workshopd proxy exited (%v), restarting", err)
			cmd = newCmd()
			if err := cmd.Start(); err != nil {
				log.Printf("cannot restart workshopd proxy: %v", err)
				return
			}
			if err := waitForSocket(listen, 5*time.Second); err != nil {
				log.Printf("workshopd proxy socket did not reappear: %v", err)
				return
			}
		}
	}()

	cleanup := func() {
		stopOnce.Do(func() {
			close(stopped)
			if cmd.Process != nil {
				cmd.Process.Kill()
			}
			os.RemoveAll(dir)
		})
	}
	return listen, cleanup, nil
}

func waitForSocket(path string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if info, err := os.Stat(path); err == nil && info.Mode()&os.ModeSocket != 0 {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return fmt.Errorf("proxy socket %s did not appear within %s", path, timeout)
}

func Run(listen, target string) error {
	ln, err := net.Listen("unix", listen)
	if err != nil {
		return err
	}
	defer ln.Close()
	if err := os.Chmod(listen, 0o600); err != nil {
		return err
	}
	for {
		conn, err := ln.Accept()
		if err != nil {
			return err
		}
		go bridge(conn, target)
	}
}

func bridge(client net.Conn, target string) {
	defer client.Close()
	upstream, err := net.Dial("unix", target)
	if err != nil {
		return
	}
	defer upstream.Close()
	done := make(chan struct{}, 2)
	go func() { io.Copy(upstream, client); done <- struct{}{} }()
	go func() { io.Copy(client, upstream); done <- struct{}{} }()
	<-done
}
