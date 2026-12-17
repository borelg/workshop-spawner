package wsdproxy

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestMain doubles as the fake proxy subprocess: Start re-executes the test
// binary with "wsd-proxy <listen> <target>", and fakeProxyMain scripts the
// exits the supervisor must survive.
func TestMain(m *testing.M) {
	if len(os.Args) > 3 && os.Args[1] == "wsd-proxy" {
		fakeProxyMain(os.Args[2], os.Args[3])
		return
	}
	os.Exit(m.Run())
}

func fakeProxyMain(listen, target string) {
	pidsPath := os.Getenv("WS_PROXY_TEST_PIDS")
	if pidsPath == "" {
		os.Exit(2)
	}
	run := 0
	if data, err := os.ReadFile(pidsPath); err == nil {
		run = bytes.Count(data, []byte("\n"))
	}
	f, err := os.OpenFile(pidsPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		os.Exit(2)
	}
	fmt.Fprintf(f, "%d\n", os.Getpid())
	f.Close()
	// Tester-added modes for independent edge probes (proxy_edge_test.go).
	switch os.Getenv("WS_PROXY_TEST_MODE") {
	case "always-serve":
		os.Remove(listen)
		if err := Run(listen, target); err != nil {
			os.Exit(1)
		}
		return
	case "prod-run":
		// Exactly what main.go's wsd-proxy subcommand does: Run, no unlink.
		if err := Run(listen, target); err != nil {
			os.Exit(1)
		}
		return
	case "vanish":
		if run == 0 {
			ln, err := net.Listen("unix", listen)
			if err != nil {
				os.Exit(1)
			}
			time.Sleep(150 * time.Millisecond)
			ln.Close()
			os.Remove(listen)
			os.Exit(0)
		}
		os.Exit(1)
	}
	switch run {
	case 0:
		ln, err := net.Listen("unix", listen)
		if err != nil {
			os.Exit(1)
		}
		time.Sleep(100 * time.Millisecond)
		ln.Close()
		os.Exit(0)
	case 1:
		// Exit without ever creating the socket: the supervisor must keep
		// retrying instead of giving up permanently.
		os.Exit(1)
	default:
		os.Remove(listen)
		if err := Run(listen, target); err != nil {
			os.Exit(1)
		}
	}
}

func TestNextRestartDelay(t *testing.T) {
	d := restartDelay
	if d != time.Second {
		t.Fatalf("initial restart delay: %s, want 1s", d)
	}
	for _, want := range []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 30 * time.Second, 30 * time.Second} {
		d = nextRestartDelay(d)
		if d != want {
			t.Fatalf("nextRestartDelay: got %s, want %s", d, want)
		}
	}
}

func TestStartSurvivesRepeatedExitsAndNeverOrphans(t *testing.T) {
	oldTimeout := socketTimeout.Load()
	socketTimeout.Store(int64(150 * time.Millisecond))
	defer socketTimeout.Store(oldTimeout)

	dir := t.TempDir()
	target := filepath.Join(dir, "target.sock")
	ln, err := net.Listen("unix", target)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				io.Copy(c, c)
			}(conn)
		}
	}()

	pidsPath := filepath.Join(dir, "pids")
	t.Setenv("WS_PROXY_TEST_PIDS", pidsPath)
	readPids := func() []int {
		data, err := os.ReadFile(pidsPath)
		if err != nil {
			return nil
		}
		var pids []int
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if pid, err := strconv.Atoi(line); err == nil {
				pids = append(pids, pid)
			}
		}
		return pids
	}

	listen, cleanup, err := Start(context.Background(), os.Getuid(), os.Getgid(), nil, target)
	if err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(15 * time.Second)
	for len(readPids()) < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("proxy did not survive repeated exits: only %d runs", len(readPids()))
		}
		time.Sleep(20 * time.Millisecond)
	}

	conn, err := net.DialTimeout("unix", listen, 3*time.Second)
	if err != nil {
		t.Fatalf("proxy not usable after restarts: %v", err)
	}
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("echo through restarted proxy: %q %v", buf, err)
	}
	conn.Close()

	cleanup()

	// Every process ever started must be dead (no orphans). A zombie entry
	// with empty cmdline is reaped shortly after; PID reuse cannot fake a
	// live wsd-proxy cmdline.
	deadline = time.Now().Add(3 * time.Second)
	for {
		var alive []int
		for _, pid := range readPids() {
			cmdline, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cmdline"))
			if err == nil && bytes.Contains(cmdline, []byte("wsd-proxy")) {
				alive = append(alive, pid)
			}
		}
		if len(alive) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("orphaned proxy processes still alive: %v", alive)
		}
		time.Sleep(20 * time.Millisecond)
	}

	count := len(readPids())
	time.Sleep(1200 * time.Millisecond) // longer than the 1s restart delay
	if got := len(readPids()); got != count {
		t.Fatalf("proxy restarted after cleanup: %d -> %d runs", count, got)
	}
}
