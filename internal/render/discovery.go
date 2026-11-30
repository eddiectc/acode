package render

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// resolveEndpoint turns an operator endpoint into a browser WebSocket URL.
// http(s) and bare ws(s) endpoints are discovered through /json/version; a ws
// URL with a path is used as given.
func resolveEndpoint(ctx context.Context, rawURL, bearer string, timeout time.Duration) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("parse web render endpoint: %w", err)
	}
	if u.Path != "" && u.Path != "/" && (u.Scheme == "ws" || u.Scheme == "wss") {
		return rawURL, nil
	}
	httpScheme := "http"
	if u.Scheme == "https" || u.Scheme == "wss" {
		httpScheme = "https"
	}
	discovery := &url.URL{Scheme: httpScheme, Host: u.Host, Path: "/json/version"}
	client := &http.Client{Timeout: timeout}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, discovery.String(), nil)
	if err != nil {
		return "", fmt.Errorf("build discovery request: %w", err)
	}
	if bearer != "" {
		request.Header.Set("Authorization", "Bearer "+bearer)
	}
	response, err := client.Do(request)
	if err != nil {
		return "", fmt.Errorf("discover CDP endpoint: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("discover CDP endpoint: %s", response.Status)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxDiscoveryBytes+1))
	if err != nil {
		return "", fmt.Errorf("read CDP version: %w", err)
	}
	if len(body) > maxDiscoveryBytes {
		return "", errors.New("CDP version response is too large")
	}
	var version struct {
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	if err := jsonv2.Unmarshal(body, &version); err != nil {
		return "", fmt.Errorf("decode CDP version: %w", err)
	}
	if version.WebSocketDebuggerURL == "" {
		return "", errors.New("CDP version response has no webSocketDebuggerUrl")
	}
	// The discovery response is the sidecar's answer, so its shape is checked
	// against the same rule the operator endpoint follows before it is dialed.
	wsURL, err := url.Parse(version.WebSocketDebuggerURL)
	if err != nil || (wsURL.Scheme != "ws" && wsURL.Scheme != "wss") ||
		wsURL.Host == "" || wsURL.Hostname() == "" || wsURL.User != nil ||
		wsURL.RawQuery != "" || wsURL.ForceQuery || wsURL.Fragment != "" {
		return "", errors.New("CDP version response has an invalid webSocketDebuggerUrl")
	}
	return version.WebSocketDebuggerURL, nil
}
