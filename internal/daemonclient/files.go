package daemonclient

import (
	"context"

	"mssh/internal/files"
	"mssh/internal/wire"
)

// FileList implements wire.Backend.
func (c *Client) FileList(ctx context.Context, req wire.FileListRequest) (*files.ListResult, error) {
	var out files.ListResult
	if err := c.call(ctx, "file.list", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// FileStat implements wire.Backend.
func (c *Client) FileStat(ctx context.Context, req wire.FileStatRequest) (*files.Entry, error) {
	var out files.Entry
	if err := c.call(ctx, "file.stat", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// FileRead implements wire.Backend.
func (c *Client) FileRead(ctx context.Context, req wire.FilePreviewRequest) (*files.Preview, error) {
	var out files.Preview
	if err := c.call(ctx, "file.read", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// FileEdit implements wire.Backend.
func (c *Client) FileEdit(ctx context.Context, req wire.FileEditRequest) (*files.EditResult, error) {
	var out files.EditResult
	if err := c.call(ctx, "file.edit", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// FileStructuredEdit implements wire.Backend.
func (c *Client) FileStructuredEdit(ctx context.Context, req wire.FileStructuredEditRequest) (*files.EditResult, error) {
	var out files.EditResult
	if err := c.call(ctx, "file.structured_edit", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// FileDelete implements wire.Backend.
func (c *Client) FileDelete(ctx context.Context, req wire.FileDeleteRequest) error {
	return c.call(ctx, "file.delete", req, nil)
}

// FileMkdir implements wire.Backend.
func (c *Client) FileMkdir(ctx context.Context, req wire.FileMkdirRequest) error {
	return c.call(ctx, "file.mkdir", req, nil)
}

// FileMove implements wire.Backend.
func (c *Client) FileMove(ctx context.Context, req wire.FileMoveRequest) error {
	return c.call(ctx, "file.move", req, nil)
}

// FileSearch implements wire.Backend.
func (c *Client) FileSearch(ctx context.Context, req wire.FileSearchRequest) (*files.SearchResult, error) {
	var out files.SearchResult
	if err := c.call(ctx, "file.search", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// FileHistory implements wire.Backend.
func (c *Client) FileHistory(ctx context.Context, req wire.FileHistoryRequest) ([]files.HistoryVersion, error) {
	var out []files.HistoryVersion
	if err := c.call(ctx, "file.history", req, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []files.HistoryVersion{}
	}
	return out, nil
}

// FileRestore implements wire.Backend.
func (c *Client) FileRestore(ctx context.Context, req wire.FileRestoreRequest) (*files.EditResult, error) {
	var out files.EditResult
	if err := c.call(ctx, "file.restore", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
