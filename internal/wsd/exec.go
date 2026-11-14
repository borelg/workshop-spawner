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
	resultRaw, changeID, err := c.doAsync(ctx, "POST", "/v1/projects/"+projectID+"/workshops/"+workshop+"/exec", nil, payload)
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

	var outBuf, errBuf bytes.Buffer
	var wg sync.WaitGroup
	wg.Add(2)
	readAll := func(conn *wsx.Conn, buf *bytes.Buffer) {
		defer wg.Done()
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			buf.Write(data)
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
	}

	result := &ExecResult{
		Stdout:   outBuf.String(),
		Stderr:   errBuf.String(),
		ExitCode: -1,
		ChangeID: changeID,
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
