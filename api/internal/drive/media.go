package drive

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// StreamMedia opens a streaming HTTP response from Google Drive forwarding any Range header (spec 008, FR-019).
// Caller MUST close res.Body. Uses zero full-file buffering to keep server memory under 256 MB.
func (c *Client) StreamMedia(ctx context.Context, userID, refreshToken, fileID, rangeHeader string) (*http.Response, error) {
	endpoint := strings.TrimRight(c.cfg.APIBase, "/") + "/drive/v3/files/" + url.PathEscape(fileID) + "?alt=media"
	res, err := c.doAuthed(ctx, userID, refreshToken, func(token string) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err == nil {
			req.Header.Set("Authorization", "Bearer "+token)
			if strings.TrimSpace(rangeHeader) != "" {
				req.Header.Set("Range", rangeHeader)
			}
		}
		return req, err
	})
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 300 && res.StatusCode != http.StatusPartialContent {
		res.Body.Close()
		return nil, fmt.Errorf("drive media: %d", res.StatusCode)
	}
	return res, nil
}
