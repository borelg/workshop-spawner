package wsd

import (
	"context"
	"net/url"
)

type ActionOptions struct {
	Mode          string `json:"mode,omitempty"`
	RefreshOption string `json:"refresh-option,omitempty"`
	Verbose       bool   `json:"verbose,omitzero"`
}

type workshopAction struct {
	Names   []string       `json:"names"`
	Action  string         `json:"action"`
	Options *ActionOptions `json:"options,omitempty"`
}

func (c *Client) workshopAction(ctx context.Context, projectID, action string, names []string, opts *ActionOptions) (string, error) {
	body := workshopAction{Names: names, Action: action, Options: opts}
	_, changeID, err := c.doAsync(ctx, "POST", "/v1/projects/"+url.PathEscape(projectID)+"/workshops", nil, body)
	return changeID, err
}

func (c *Client) Launch(ctx context.Context, projectID string, names []string) (string, error) {
	return c.workshopAction(ctx, projectID, "launch", names, &ActionOptions{Mode: "transactional"})
}

func (c *Client) Start(ctx context.Context, projectID string, names []string) (string, error) {
	return c.workshopAction(ctx, projectID, "start", names, nil)
}

func (c *Client) Stop(ctx context.Context, projectID string, names []string) (string, error) {
	return c.workshopAction(ctx, projectID, "stop", names, nil)
}

func (c *Client) Refresh(ctx context.Context, projectID string, names []string) (string, error) {
	return c.workshopAction(ctx, projectID, "refresh", names, &ActionOptions{Mode: "transactional", RefreshOption: "update"})
}

func (c *Client) Restore(ctx context.Context, projectID string, names []string) (string, error) {
	return c.workshopAction(ctx, projectID, "refresh", names, &ActionOptions{Mode: "transactional", RefreshOption: "restore"})
}

func (c *Client) Remove(ctx context.Context, projectID string, names []string) (string, error) {
	return c.workshopAction(ctx, projectID, "remove", names, nil)
}

type remountRequest struct {
	Action     string   `json:"action"`
	Plug       *PlugRef `json:"plug"`
	HostSource string   `json:"host-source"`
}

func (c *Client) Remount(ctx context.Context, plug *PlugRef, hostSource string) (string, error) {
	body := remountRequest{Action: "remount", Plug: plug, HostSource: hostSource}
	_, changeID, err := c.doAsync(ctx, "POST", "/v1/projects/"+url.PathEscape(plug.ProjectID)+"/workshops/"+url.PathEscape(plug.Workshop)+"/mounts", nil, body)
	return changeID, err
}
