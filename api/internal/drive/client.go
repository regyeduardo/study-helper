// Package drive implements a lightweight pure-HTTP Google Drive v3 client for appDataFolder operations (spec 008, FR-018–FR-021).
package drive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

var (
	// ErrReconnectRequired means Google rejected the refresh token or Drive scope and the user must reconnect once via the server.
	ErrReconnectRequired = errors.New("drive_reconnect_required")
	// ErrQuotaExceeded means the user's own Google Drive storage is full.
	ErrQuotaExceeded = errors.New("drive_quota_exceeded")
	// ErrNotFound means the Drive file no longer exists.
	ErrNotFound = errors.New("drive_not_found")
)

type Config struct {
	ClientID     string
	ClientSecret string
	TokenURL     string
	APIBase      string
	HTTP         *http.Client
	Now          func() time.Time
	OnReconnect  func(userID, reason string)
}

type File struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	MimeType     string `json:"mimeType"`
	Size         int64  `json:"size,string"`
	ModifiedTime string `json:"modifiedTime"`
}

type cachedToken struct {
	token   string
	expires time.Time
}

type Client struct {
	cfg    Config
	mu     sync.Mutex
	tokens map[string]cachedToken
}

func NewClient(cfg Config) *Client {
	if cfg.TokenURL == "" {
		cfg.TokenURL = "https://oauth2.googleapis.com/token"
	}
	if cfg.APIBase == "" {
		cfg.APIBase = "https://www.googleapis.com"
	}
	if cfg.HTTP == nil {
		cfg.HTTP = &http.Client{Timeout: 60 * time.Second}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Client{cfg: cfg, tokens: map[string]cachedToken{}}
}

func (c *Client) accessToken(ctx context.Context, userID, refreshToken string, force bool) (string, error) {
	if strings.TrimSpace(refreshToken) == "" {
		return "", ErrReconnectRequired
	}
	now := c.cfg.Now()
	c.mu.Lock()
	if !force {
		if hit, ok := c.tokens[userID]; ok && hit.expires.After(now.Add(60*time.Second)) {
			c.mu.Unlock()
			return hit.token, nil
		}
	}
	c.mu.Unlock()

	form := url.Values{
		"client_id":     {c.cfg.ClientID},
		"client_secret": {c.cfg.ClientSecret},
		"refresh_token": {refreshToken},
		"grant_type":    {"refresh_token"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := c.cfg.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 16<<10))
	if res.StatusCode != http.StatusOK {
		if strings.Contains(string(raw), "invalid_grant") || res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
			if c.cfg.OnReconnect != nil {
				c.cfg.OnReconnect(userID, "invalid_grant")
			}
			return "", ErrReconnectRequired
		}
		return "", fmt.Errorf("google token refresh: %d", res.StatusCode)
	}
	var parsed struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if json.Unmarshal(raw, &parsed) != nil || parsed.AccessToken == "" {
		return "", errors.New("google token refresh: empty access_token")
	}
	ttl := time.Duration(parsed.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = 50 * time.Minute
	}
	c.mu.Lock()
	c.tokens[userID] = cachedToken{token: parsed.AccessToken, expires: now.Add(ttl)}
	c.mu.Unlock()
	return parsed.AccessToken, nil
}

func (c *Client) doAuthed(ctx context.Context, userID, refreshToken string, makeReq func(token string) (*http.Request, error)) (*http.Response, error) {
	token, err := c.accessToken(ctx, userID, refreshToken, false)
	if err != nil {
		return nil, err
	}
	req, err := makeReq(token)
	if err != nil {
		return nil, err
	}
	res, err := c.cfg.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode == http.StatusUnauthorized {
		res.Body.Close()
		token, err = c.accessToken(ctx, userID, refreshToken, true)
		if err != nil {
			return nil, err
		}
		req, err = makeReq(token)
		if err != nil {
			return nil, err
		}
		res, err = c.cfg.HTTP.Do(req)
		if err != nil {
			return nil, err
		}
	}
	if res.StatusCode == http.StatusNotFound {
		res.Body.Close()
		return nil, ErrNotFound
	}
	if res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusUnauthorized {
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 8<<10))
		res.Body.Close()
		if strings.Contains(string(raw), "storageQuotaExceeded") {
			return nil, ErrQuotaExceeded
		}
		if c.cfg.OnReconnect != nil {
			c.cfg.OnReconnect(userID, fmt.Sprintf("drive_%d", res.StatusCode))
		}
		return nil, ErrReconnectRequired
	}
	return res, nil
}

// ListAppData lists files matching an optional Drive query in appDataFolder.
func (c *Client) ListAppData(ctx context.Context, userID, refreshToken, query string) ([]File, error) {
	q := url.Values{
		"spaces":   {"appDataFolder"},
		"pageSize": {"1000"},
		"fields":   {"files(id,name,mimeType,size,modifiedTime)"},
	}
	if strings.TrimSpace(query) != "" {
		q.Set("q", query)
	}
	endpoint := strings.TrimRight(c.cfg.APIBase, "/") + "/drive/v3/files?" + q.Encode()
	res, err := c.doAuthed(ctx, userID, refreshToken, func(token string) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err == nil {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		return req, err
	})
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return nil, fmt.Errorf("drive list: %d", res.StatusCode)
	}
	var body struct {
		Files []File `json:"files"`
	}
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		return nil, err
	}
	return body.Files, nil
}

// ReadFile downloads a small/JSON/text file from Google Drive.
func (c *Client) ReadFile(ctx context.Context, userID, refreshToken, fileID string) ([]byte, error) {
	res, err := c.StreamMedia(ctx, userID, refreshToken, fileID, "")
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	return io.ReadAll(io.LimitReader(res.Body, 64<<20))
}

// UploadBytes writes or updates a file in appDataFolder.
func (c *Client) UploadBytes(ctx context.Context, userID, refreshToken, existingID, name, mime string, data []byte) (string, error) {
	if mime == "" {
		mime = "application/octet-stream"
	}
	method := http.MethodPost
	endpoint := strings.TrimRight(c.cfg.APIBase, "/") + "/upload/drive/v3/files?uploadType=media&name=" + url.QueryEscape(name)
	if existingID != "" {
		method = http.MethodPatch
		endpoint = strings.TrimRight(c.cfg.APIBase, "/") + "/upload/drive/v3/files/" + url.PathEscape(existingID) + "?uploadType=media"
	}
	res, err := c.doAuthed(ctx, userID, refreshToken, func(token string) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(data))
		if err == nil {
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", mime)
		}
		return req, err
	})
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return "", fmt.Errorf("drive upload: %d", res.StatusCode)
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil || out.ID == "" {
		return existingID, err
	}
	return out.ID, nil
}

// DeleteFile permanently removes a file from Google Drive.
func (c *Client) DeleteFile(ctx context.Context, userID, refreshToken, fileID string) error {
	endpoint := strings.TrimRight(c.cfg.APIBase, "/") + "/drive/v3/files/" + url.PathEscape(fileID)
	res, err := c.doAuthed(ctx, userID, refreshToken, func(token string) (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodDelete, endpoint, nil)
		if err == nil {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		return req, err
	})
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode >= 300 {
		return fmt.Errorf("drive delete: %d", res.StatusCode)
	}
	return nil
}
