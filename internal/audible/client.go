package audible

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client is an authenticated Audible API client.
type Client struct {
	Auth *Auth
	HTTP *http.Client
	UA   string
}

// New returns a client using the auth file and a sane timeout.
func New(a *Auth) *Client {
	return &Client{
		Auth: a,
		HTTP: &http.Client{Timeout: 60 * time.Second},
		UA:   "Audible/" + AppVersion + " (iPhone; iOS " + OSVersion + ")",
	}
}

// APIGet performs a signed GET against the Audible API.
func (c *Client) APIGet(ctx context.Context, path string, query url.Values) ([]byte, http.Header, error) {
	u := c.Auth.BaseURL + "/" + strings.TrimPrefix(path, "/")
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	return c.request(ctx, http.MethodGet, u, nil, nil)
}

// APIPost performs a signed POST against the Audible API.
func (c *Client) APIPost(ctx context.Context, path string, body any, headers map[string]string) ([]byte, http.Header, error) {
	u := c.Auth.BaseURL + "/" + strings.TrimPrefix(path, "/")
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, nil, err
	}
	return c.request(ctx, http.MethodPost, u, raw, headers)
}

// Request performs any signed request.
func (c *Client) Request(ctx context.Context, method, rawURL string, body []byte, headers map[string]string) ([]byte, http.Header, error) {
	return c.request(ctx, method, rawURL, body, headers)
}

func (c *Client) request(ctx context.Context, method, rawURL string, body []byte, headers map[string]string) ([]byte, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, method, rawURL, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	if c.UA != "" {
		req.Header.Set("User-Agent", c.UA)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")

	if sig := c.Auth.Sign(method, req.URL.RequestURI(), body); sig != nil {
		for k, v := range sig {
			req.Header.Set(k, v)
		}
		// Some Audible endpoints accept or prefer a fresh bearer token even
		// when the request is signed. Include it when we have one.
		if c.Auth.AccessTokenValid() {
			req.Header.Set("x-amz-access-token", c.Auth.AccessToken())
		}
	} else {
		if !c.Auth.AccessTokenValid() && c.Auth.File.RefreshToken != "" {
			if err := c.Auth.Refresh(ctx); err != nil {
				return nil, nil, err
			}
		}
		tok := c.Auth.AccessToken()
		if tok == "" {
			return nil, nil, fmt.Errorf("audible: no access token or signing key")
		}
		req.Header.Set("x-amz-access-token", tok)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, resp.Header, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return raw, resp.Header, fmt.Errorf("audible: %s %s: HTTP %d: %s", method, req.URL.Path, resp.StatusCode, snippet(raw))
	}
	return raw, resp.Header, nil
}

func readAllLimited(r io.Reader) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r, 8<<20))
}

func postForm(ctx context.Context, rawURL string, form map[string]string) ([]byte, int, error) {
	values := url.Values{}
	for k, v := range form {
		values.Set(k, v)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, strings.NewReader(values.Encode()))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "Audible/"+AppVersion)
	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return raw, resp.StatusCode, err
}
