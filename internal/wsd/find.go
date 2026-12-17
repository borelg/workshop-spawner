package wsd

import (
	"context"
	"net/url"
)

func (c *Client) FindSdks(ctx context.Context, q string) ([]SdkSummary, error) {
	query := url.Values{}
	query.Set("q", q)
	var sdks []SdkSummary
	if err := c.doSync(ctx, "GET", "/v1/find", query, nil, &sdks); err != nil {
		return nil, err
	}
	return sdks, nil
}

func (c *Client) SdkInfo(ctx context.Context, name string) (*SdkFullInfo, error) {
	var info SdkFullInfo
	if err := c.doSync(ctx, "GET", "/v1/sdks/"+url.PathEscape(name), nil, nil, &info); err != nil {
		return nil, err
	}
	return &info, nil
}
