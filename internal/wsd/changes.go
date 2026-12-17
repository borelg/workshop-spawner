package wsd

import (
	"context"
	"net/url"
	"strconv"
	"time"
)

func (c *Client) Change(ctx context.Context, id string, verbose bool) (*Change, error) {
	query := url.Values{}
	query.Set("verbose", strconv.FormatBool(verbose))
	var chg Change
	if err := c.doSync(ctx, "GET", "/v1/changes/"+id, query, nil, &chg); err != nil {
		return nil, err
	}
	return &chg, nil
}

func (c *Client) WaitChange(ctx context.Context, id string, timeout time.Duration) (*Change, error) {
	query := url.Values{}
	if timeout > 0 {
		query.Set("timeout", timeout.String())
		bound := c.requestTimeout()
		if timeout+5*time.Second > bound {
			bound = timeout + 5*time.Second
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, bound)
		defer cancel()
	}
	// timeout == 0 is an intentional long-poll (launch/stop can take
	// minutes); it stays bounded only by the caller's cancellable ctx.
	var chg Change
	if err := c.doSyncCtx(ctx, "GET", "/v1/changes/"+id+"/wait", query, nil, &chg); err != nil {
		return nil, err
	}
	return &chg, nil
}

func (c *Client) Changes(ctx context.Context, selector string) ([]*Change, error) {
	query := url.Values{}
	if selector != "" {
		query.Set("select", selector)
	}
	var chgs []*Change
	if err := c.doSync(ctx, "GET", "/v1/changes", query, nil, &chgs); err != nil {
		return nil, err
	}
	return chgs, nil
}

func (c *Client) AbortChange(ctx context.Context, id string) (*Change, error) {
	var chg Change
	body := map[string]string{"action": "abort"}
	if err := c.doSync(ctx, "POST", "/v1/changes/"+id, nil, body, &chg); err != nil {
		return nil, err
	}
	return &chg, nil
}
