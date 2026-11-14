package wsdproxy

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRunBridges(t *testing.T) {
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

	listen := filepath.Join(dir, "proxy.sock")
	errCh := make(chan error, 1)
	go func() { errCh <- Run(listen, target) }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if info, err := os.Stat(listen); err == nil && info.Mode()&os.ModeSocket != 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("proxy socket did not appear")
		}
		time.Sleep(10 * time.Millisecond)
	}

	conn, err := net.DialTimeout("unix", listen, 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("ping-through-proxy")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	if string(buf[:n]) != "ping-through-proxy" {
		t.Fatalf("echo: %q", buf[:n])
	}
}
