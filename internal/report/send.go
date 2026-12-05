package report

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// DefaultAPIURL is used when RESTOREPROOF_API_URL is unset.
const DefaultAPIURL = "https://restoreproof.org"

// ErrUnauthorized is returned for a 401: the API key is invalid. The CLI
// treats it as fatal; every other reporting failure is only a warning.
var ErrUnauthorized = errors.New("RestoreProof rejected the API key (401): check RESTOREPROOF_API_KEY")

// Client posts reports to the API.
type Client struct {
	BaseURL string
	APIKey  string
	HTTP    *http.Client
	// Sleep is overridable for tests.
	Sleep    func(time.Duration)
	Attempts int
}

// Result is the API's 201 response.
type Result struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}

// Send POSTs r. It retries 5xx and network errors with exponential backoff.
func (c *Client) Send(ctx context.Context, r *Report) (*Result, error) {
	body, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	attempts, sleep := c.Attempts, c.Sleep
	if attempts == 0 {
		attempts = 3
	}
	if sleep == nil {
		sleep = time.Sleep
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	url := strings.TrimRight(c.BaseURL, "/") + "/v1/runs"

	var lastErr error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			sleep(time.Duration(1<<(i-1)) * time.Second)
		}
		res, retry, err := c.post(ctx, hc, url, body)
		if err == nil {
			return res, nil
		}
		if !retry || ctx.Err() != nil {
			return nil, err
		}
		lastErr = err
	}
	return nil, fmt.Errorf("giving up after %d attempts: %w", attempts, lastErr)
}

func (c *Client) post(ctx context.Context, hc *http.Client, url string, body []byte) (*Result, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		// Strip the URL-bearing wrapper; the message is enough and holds no key.
		return nil, true, fmt.Errorf("network error: %w", errors.Unwrap(err))
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	switch {
	case resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusOK:
		var out Result
		_ = json.Unmarshal(data, &out)
		return &out, false, nil
	case resp.StatusCode == http.StatusUnauthorized:
		return nil, false, ErrUnauthorized
	case resp.StatusCode == http.StatusPaymentRequired:
		return nil, false, fmt.Errorf("plan limit reached (402): %s", apiMessage(data))
	case resp.StatusCode == http.StatusUnprocessableEntity:
		return nil, false, fmt.Errorf("API rejected the report (422): %s", apiMessage(data))
	case resp.StatusCode >= 500:
		return nil, true, fmt.Errorf("server error (%d): %s", resp.StatusCode, apiMessage(data))
	}
	return nil, false, fmt.Errorf("unexpected response (%d): %s", resp.StatusCode, apiMessage(data))
}

// apiMessage extracts a human message from a JSON error body, or a bounded raw excerpt.
func apiMessage(data []byte) string {
	var m struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(data, &m) == nil {
		if m.Message != "" {
			return m.Message
		}
		if m.Error != "" {
			return m.Error
		}
	}
	s := strings.TrimSpace(string(data))
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	if s == "" {
		return "(empty response)"
	}
	return s
}
