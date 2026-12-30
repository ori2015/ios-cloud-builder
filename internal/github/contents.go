package github

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// File is one file read through the contents API.
type File struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	SHA     string `json:"sha"`
	Type    string `json:"type"`
	Content string `json:"content"`
}

// Decode returns the file's bytes; GitHub wraps the base64 text in newlines.
func (f *File) Decode() ([]byte, error) {
	return base64.StdEncoding.DecodeString(strings.ReplaceAll(f.Content, "\n", ""))
}

// HeadSHA returns the commit at the tip of branch.
func (c *Client) HeadSHA(ctx context.Context, owner, repo, branch string) (string, error) {
	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	if err := c.do(ctx, fmt.Sprintf("/repos/%s/%s/git/ref/heads/%s", owner, repo, branch), &ref); err != nil {
		return "", fmt.Errorf("read branch head: %w", err)
	}
	return ref.Object.SHA, nil
}

// ListDirectory lists a directory at a commit. A missing directory is empty.
func (c *Client) ListDirectory(ctx context.Context, owner, repo, dir, ref string) ([]File, error) {
	var files []File
	err := c.do(ctx, fmt.Sprintf("/repos/%s/%s/contents/%s?ref=%s", owner, repo, dir, ref), &files)
	if IsNotFound(err) {
		return nil, nil
	}
	return files, err
}

// GetFile reads one file at a commit, or nil when it does not exist.
func (c *Client) GetFile(ctx context.Context, owner, repo, path, ref string) (*File, error) {
	var file File
	err := c.do(ctx, fmt.Sprintf("/repos/%s/%s/contents/%s?ref=%s", owner, repo, path, ref), &file)
	if IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &file, nil
}

// PutFile creates (sha empty) or replaces a file. GitHub rejects the write when
// sha is no longer current, so a concurrent change is never overwritten. It
// returns the written file's new blob SHA.
func (c *Client) PutFile(ctx context.Context, owner, repo, branch, path, sha, message string, content []byte) (string, error) {
	body := map[string]string{"message": message, "branch": branch, "content": base64.StdEncoding.EncodeToString(content)}
	if sha != "" {
		body["sha"] = sha
	}
	resp, err := c.request(ctx, "PUT", fmt.Sprintf("/repos/%s/%s/contents/%s", owner, repo, path), body)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return "", errors.New("write " + path + ": " + resp.Status + " " + string(detail))
	}
	var written struct {
		Content File `json:"content"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&written); err != nil {
		return "", fmt.Errorf("decode the write of %s: %w", path, err)
	}
	return written.Content.SHA, nil
}
