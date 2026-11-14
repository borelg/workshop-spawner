package wsx

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func startWSServer(t *testing.T, handler func(c *Conn)) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := Accept(w, r)
		if err != nil {
			t.Errorf("accept: %v", err)
			return
		}
		handler(conn)
	}))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

func dial(t *testing.T, url string) *Conn {
	t.Helper()
	host := strings.TrimPrefix(url, "ws://")
	raw, err := net.DialTimeout("tcp", host, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := Upgrade(raw, "/test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func TestEcho(t *testing.T) {
	url := startWSServer(t, func(c *Conn) {
		defer c.Close()
		op, data, err := c.ReadMessage()
		if err != nil {
			t.Errorf("server read: %v", err)
			return
		}
		c.WriteMessage(op, data)
	})
	c := dial(t, url)
	if err := c.WriteMessage(1, []byte("hello spawner")); err != nil {
		t.Fatal(err)
	}
	op, data, err := c.ReadMessage()
	if err != nil || op != 1 || string(data) != "hello spawner" {
		t.Fatalf("echo: %d %q %v", op, data, err)
	}
}

func TestServerPushAndClose(t *testing.T) {
	url := startWSServer(t, func(c *Conn) {
		c.WriteMessage(1, []byte("part1 "))
		c.WriteMessage(1, []byte("part2"))
		c.Close()
	})
	c := dial(t, url)
	var got []byte
	for {
		_, data, err := c.ReadMessage()
		if err != nil {
			break
		}
		got = append(got, data...)
	}
	if string(got) != "part1 part2" {
		t.Fatalf("got %q", got)
	}
}

func TestFragmentation(t *testing.T) {
	url := startWSServer(t, func(c *Conn) {
		defer c.Close()
		c.writeFrame(false, 1, []byte("frag-"))
		c.writeFrame(true, 0, []byte("mented"))
	})
	c := dial(t, url)
	op, data, err := c.ReadMessage()
	if err != nil || op != 1 || string(data) != "frag-mented" {
		t.Fatalf("fragmented: %d %q %v", op, data, err)
	}
}

func TestLargePayload(t *testing.T) {
	payload := strings.Repeat("x", 200000)
	url := startWSServer(t, func(c *Conn) {
		defer c.Close()
		c.WriteMessage(2, []byte(payload))
	})
	c := dial(t, url)
	op, data, err := c.ReadMessage()
	if err != nil || op != 2 || string(data) != payload {
		t.Fatalf("large: op=%d len=%d err=%v", op, len(data), err)
	}
}

func TestPingPong(t *testing.T) {
	url := startWSServer(t, func(c *Conn) {
		defer c.Close()
		c.writeFrame(true, 9, []byte("ping"))
		_, op, data, err := c.readFrame()
		if err != nil || op != 10 || string(data) != "ping" {
			t.Errorf("expected pong, got %d %q %v", op, data, err)
		}
		c.WriteMessage(1, []byte("after-ping"))
	})
	c := dial(t, url)
	_, data, err := c.ReadMessage()
	if err != nil || string(data) != "after-ping" {
		t.Fatalf("after ping: %q %v", data, err)
	}
}
