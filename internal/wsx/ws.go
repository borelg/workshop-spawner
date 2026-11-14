package wsx

import (
	"bufio"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"time"
)

const guid = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

const maxMessageSize = 32 << 20

var ErrClosed = errors.New("websocket closed")

type Conn struct {
	raw    net.Conn
	br     *bufio.Reader
	mu     sync.Mutex
	server bool
}

func acceptKey(key string) string {
	h := sha1.Sum([]byte(key + guid))
	return base64.StdEncoding.EncodeToString(h[:])
}

func Upgrade(raw net.Conn, path string) (*Conn, error) {
	keyBytes := make([]byte, 16)
	if _, err := rand.Read(keyBytes); err != nil {
		return nil, err
	}
	key := base64.StdEncoding.EncodeToString(keyBytes)
	req := "GET " + path + " HTTP/1.1\r\n" +
		"Host: localhost\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Key: " + key + "\r\n" +
		"Sec-WebSocket-Version: 13\r\n\r\n"
	if err := raw.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
		return nil, err
	}
	if _, err := raw.Write([]byte(req)); err != nil {
		return nil, err
	}
	br := bufio.NewReader(raw)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		return nil, fmt.Errorf("websocket handshake: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		return nil, fmt.Errorf("websocket handshake: HTTP %d", resp.StatusCode)
	}
	if resp.Header.Get("Sec-WebSocket-Accept") != acceptKey(key) {
		return nil, errors.New("websocket handshake: bad accept key")
	}
	if err := raw.SetDeadline(time.Time{}); err != nil {
		return nil, err
	}
	return &Conn{raw: raw, br: br}, nil
}

func Accept(w http.ResponseWriter, r *http.Request) (*Conn, error) {
	if r.Header.Get("Sec-WebSocket-Key") == "" {
		return nil, errors.New("not a websocket request")
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		return nil, errors.New("response writer does not support hijacking")
	}
	conn, brw, err := hj.Hijack()
	if err != nil {
		return nil, err
	}
	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + acceptKey(r.Header.Get("Sec-WebSocket-Key")) + "\r\n\r\n"
	if _, err := conn.Write([]byte(resp)); err != nil {
		conn.Close()
		return nil, err
	}
	return &Conn{raw: conn, br: brw.Reader, server: true}, nil
}

func (c *Conn) readFrame() (fin bool, opcode int, payload []byte, err error) {
	var hdr [2]byte
	if _, err := io.ReadFull(c.br, hdr[:]); err != nil {
		return false, 0, nil, err
	}
	fin = hdr[0]&0x80 != 0
	opcode = int(hdr[0] & 0x0f)
	masked := hdr[1]&0x80 != 0
	length := uint64(hdr[1] & 0x7f)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return false, 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			return false, 0, nil, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	if length > maxMessageSize {
		return false, 0, nil, errors.New("websocket frame too large")
	}
	var maskKey [4]byte
	if masked {
		if _, err := io.ReadFull(c.br, maskKey[:]); err != nil {
			return false, 0, nil, err
		}
	} else if c.server {
		return false, 0, nil, errors.New("client frame not masked")
	}
	payload = make([]byte, length)
	if _, err := io.ReadFull(c.br, payload); err != nil {
		return false, 0, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= maskKey[i%4]
		}
	}
	return fin, opcode, payload, nil
}

func (c *Conn) writeFrame(fin bool, opcode int, payload []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	var hdr []byte
	first := byte(opcode)
	if fin {
		first |= 0x80
	}
	length := len(payload)
	maskBit := byte(0)
	if !c.server {
		maskBit = 0x80
	}
	switch {
	case length < 126:
		hdr = []byte{first, maskBit | byte(length)}
	case length < 65536:
		hdr = make([]byte, 4)
		hdr[0] = first
		hdr[1] = maskBit | 126
		binary.BigEndian.PutUint16(hdr[2:], uint16(length))
	default:
		hdr = make([]byte, 10)
		hdr[0] = first
		hdr[1] = maskBit | 127
		binary.BigEndian.PutUint64(hdr[2:], uint64(length))
	}
	if !c.server {
		var maskKey [4]byte
		if _, err := rand.Read(maskKey[:]); err != nil {
			return err
		}
		hdr = append(hdr, maskKey[:]...)
		masked := make([]byte, length)
		for i := range payload {
			masked[i] = payload[i] ^ maskKey[i%4]
		}
		payload = masked
	}
	if _, err := c.raw.Write(hdr); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := c.raw.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

func (c *Conn) ReadMessage() (opcode int, payload []byte, err error) {
	var msgOpcode int
	var msg []byte
	for {
		fin, op, data, err := c.readFrame()
		if err != nil {
			return 0, nil, err
		}
		switch op {
		case 8:
			return 0, nil, ErrClosed
		case 9:
			if err := c.writeFrame(true, 10, data); err != nil {
				return 0, nil, err
			}
			continue
		case 10:
			continue
		case 0, 1, 2:
			if op != 0 {
				msgOpcode = op
				msg = append([]byte(nil), data...)
			} else {
				msg = append(msg, data...)
			}
			if len(msg) > maxMessageSize {
				return 0, nil, errors.New("websocket message too large")
			}
			if fin {
				return msgOpcode, msg, nil
			}
		default:
			return 0, nil, fmt.Errorf("unexpected websocket opcode %d", op)
		}
	}
}

func (c *Conn) WriteMessage(opcode int, payload []byte) error {
	return c.writeFrame(true, opcode, payload)
}

func (c *Conn) Close() error {
	_ = c.writeFrame(true, 8, nil)
	return c.raw.Close()
}
