package wsd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"sync"
	"time"

	"workshop-spawner/internal/wsx"
)

func (c *Client) dialWS(ctx context.Context, path string) (*wsx.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, c.requestTimeout())
	defer cancel()
	var d net.Dialer
	var raw net.Conn
	var err error
	if c.socketPath != "" {
		raw, err = d.DialContext(ctx, "unix", c.socketPath)
	} else {
		u, perr := url.Parse(c.baseURL)
		if perr != nil {
			return nil, perr
		}
		raw, err = d.DialContext(ctx, "tcp", u.Host)
	}
	if err != nil {
		return nil, err
	}
	conn, err := wsx.Upgrade(raw, path)
	if err != nil {
		raw.Close()
		return nil, err
	}
	return conn, nil
}

type execPayload struct {
	Command     []string          `json:"command"`
	Environment map[string]string `json:"environment,omitempty"`
	WorkingDir  string            `json:"working-dir,omitempty"`
	UserID      *int              `json:"user-id,omitempty"`
	GroupID     *int              `json:"group-id,omitempty"`
	Timeout     string            `json:"timeout,omitempty"`
	Terminal    bool              `json:"terminal,omitempty"`
	Interactive bool              `json:"interactive,omitempty"`
	SplitStderr bool              `json:"split-stderr,omitempty"`
}

const maxExecOutput = 1 << 20

// cappedBuffer keeps at most maxExecOutput bytes and notes any truncation.
// Only the reader goroutine writes; readers are joined before the result
// is built.
type cappedBuffer struct {
	buf       bytes.Buffer
	truncated bool
}

func (b *cappedBuffer) write(p []byte) {
	remain := maxExecOutput - b.buf.Len()
	if remain <= 0 {
		b.truncated = true
		return
	}
	if len(p) > remain {
		b.buf.Write(p[:remain])
		b.truncated = true
		return
	}
	b.buf.Write(p)
}

func (b *cappedBuffer) String() string { return b.buf.String() }

func (c *Client) Exec(ctx context.Context, projectID, workshop string, opts ExecOptions) (*ExecResult, error) {
	payload := execPayload{
		Command:     opts.Command,
		Environment: opts.Environment,
		WorkingDir:  opts.WorkingDir,
		UserID:      opts.UserID,
		GroupID:     opts.GroupID,
	}
	if opts.Timeout > 0 {
		payload.Timeout = opts.Timeout.String()
	}
	resultRaw, changeID, err := c.doAsync(ctx, "POST", "/v1/projects/"+url.PathEscape(projectID)+"/workshops/"+url.PathEscape(workshop)+"/exec", nil, payload)
	if err != nil {
		return nil, err
	}
	var er struct {
		TaskID string `json:"task-id"`
	}
	if err := json.Unmarshal(resultRaw, &er); err != nil || er.TaskID == "" {
		return nil, fmt.Errorf("exec response without task-id")
	}

	wsBase := "/v1/tasks/" + er.TaskID + "/websocket/"
	control, err := c.dialWS(ctx, wsBase+"control")
	if err != nil {
		return nil, fmt.Errorf("exec control websocket: %w", err)
	}
	defer control.Close()
	stdio, err := c.dialWS(ctx, wsBase+"stdio")
	if err != nil {
		return nil, fmt.Errorf("exec stdio websocket: %w", err)
	}
	stdio.Close()
	stdout, err := c.dialWS(ctx, wsBase+"stdout")
	if err != nil {
		return nil, fmt.Errorf("exec stdout websocket: %w", err)
	}
	defer stdout.Close()
	stderr, err := c.dialWS(ctx, wsBase+"stderr")
	if err != nil {
		return nil, fmt.Errorf("exec stderr websocket: %w", err)
	}
	defer stderr.Close()

	var outBuf, errBuf cappedBuffer
	var wg sync.WaitGroup
	wg.Add(2)
	readAll := func(conn *wsx.Conn, buf *cappedBuffer) {
		defer wg.Done()
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			buf.write(data)
		}
	}
	go readAll(stdout, &outBuf)
	go readAll(stderr, &errBuf)

	waitTimeout := time.Duration(0)
	if opts.Timeout > 0 {
		waitTimeout = opts.Timeout + 10*time.Second
	}
	chg, err := c.WaitChange(ctx, changeID, waitTimeout)
	if err != nil {
		return nil, fmt.Errorf("cannot wait for exec: %w", err)
	}

	flushed := make(chan struct{})
	go func() {
		wg.Wait()
		close(flushed)
	}()
	select {
	case <-flushed:
	case <-time.After(5 * time.Second):
		// Readers may still be blocked on the websockets: close them and
		// join the readers before touching the buffers.
		stdout.Close()
		stderr.Close()
		wg.Wait()
	}

	result := &ExecResult{
		Stdout:    outBuf.String(),
		Stderr:    errBuf.String(),
		ExitCode:  -1,
		ChangeID:  changeID,
		Truncated: outBuf.truncated || errBuf.truncated,
	}
	if chg.Err != "" {
		return result, errors.New(chg.Err)
	}
	for _, task := range chg.Tasks {
		if task.Kind == "exec" {
			if code, ok := task.Data["exit-code"].(float64); ok {
				result.ExitCode = int(code)
			}
		}
	}
	if result.ExitCode != 0 {
		return result, fmt.Errorf("exit status %d", result.ExitCode)
	}
	return result, nil
}
