package wsd

import (
	"context"
	"net/url"
)

func (c *Client) Projects(ctx context.Context) ([]Project, error) {
	var projects []Project
	if err := c.doSync(ctx, "GET", "/v1/projects", nil, nil, &projects); err != nil {
		return nil, err
	}
	return projects, nil
}

func (c *Client) EnsureProject(ctx context.Context, path string) (*Project, error) {
	var project Project
	body := map[string]string{"path": path}
	if err := c.doSync(ctx, "POST", "/v1/projects", nil, body, &project); err != nil {
		return nil, err
	}
	return &project, nil
}

func (c *Client) Workshops(ctx context.Context, projectID string) (*Workshops, error) {
	query := url.Values{}
	query.Set("state", "available")
	var ws Workshops
	if err := c.doSync(ctx, "GET", "/v1/projects/"+url.PathEscape(projectID)+"/workshops", query, nil, &ws); err != nil {
		return nil, err
	}
	return &ws, nil
}

func (c *Client) Workshop(ctx context.Context, projectID, name string) (*Workshop, error) {
	var w Workshop
	if err := c.doSync(ctx, "GET", "/v1/projects/"+url.PathEscape(projectID)+"/workshops/"+url.PathEscape(name), nil, nil, &w); err != nil {
		return nil, err
	}
	return &w, nil
}

func (c *Client) WorkshopActions(ctx context.Context, projectID, name string) (map[string]Action, error) {
	var actions map[string]Action
	if err := c.doSync(ctx, "GET", "/v1/projects/"+url.PathEscape(projectID)+"/workshops/"+url.PathEscape(name)+"/actions", nil, nil, &actions); err != nil {
		return nil, err
	}
	return actions, nil
}
