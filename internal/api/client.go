// Package api is the HTTP client for the Battlemat API: one request at a
// time, with the token, the retries a rate limit asks for, and the server's
// refusals turned into errors a command can report.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/battlecorp/battlemat-cli/internal/fail"
)

// Client talks to one server as one credential.
type Client struct {
	// BaseURL is the server's address, without a trailing slash.
	BaseURL   string
	Token     string
	UserAgent string
	HTTP      *http.Client
	// MaxRateLimitRetries is how many times a 429 is waited out.
	MaxRateLimitRetries int
	// MaxRetryWait is the longest a single wait may be.
	MaxRetryWait time.Duration
	// Sleep waits; tests replace it.
	Sleep func(context.Context, time.Duration) error
	// OnRetry is told of each wait before it starts.
	OnRetry func(wait time.Duration, attempt int)
}

// Request is one call.
type Request struct {
	Method string
	// Path is the route with its parameters filled in ("/mats/abc").
	Path   string
	Query  url.Values
	Header http.Header
	// Body is sent as JSON, unless Raw is set.
	Body any
	// Raw is a body sent as it is, with ContentType.
	Raw         []byte
	ContentType string
	// NoAuth sends no token: the routes that start a sign-in.
	NoAuth bool
}

// Response is what the server answered.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

// JSON decodes the answer's body.
func (r *Response) JSON(out any) error {
	if len(bytes.TrimSpace(r.Body)) == 0 {
		return nil
	}
	if err := json.Unmarshal(r.Body, out); err != nil {
		return fail.New(fail.Network, "the server's answer is not JSON: %v", err)
	}
	return nil
}

// Do sends a request. An answer that is not a success is an error.
func (c *Client) Do(ctx context.Context, req Request) (*Response, error) {
	body, contentType := req.Raw, req.ContentType
	if req.Body != nil && req.Raw == nil {
		encoded, err := Marshal(req.Body)
		if err != nil {
			return nil, err
		}
		body, contentType = encoded, "application/json"
	}
	target := strings.TrimRight(c.BaseURL, "/") + req.Path
	if len(req.Query) > 0 {
		target += "?" + req.Query.Encode()
	}

	for attempt := 0; ; attempt++ {
		httpReq, err := http.NewRequestWithContext(ctx, req.Method, target, bytes.NewReader(body))
		if err != nil {
			return nil, fail.Usagef("cannot build the request: %v", err)
		}
		for name, values := range req.Header {
			httpReq.Header[name] = values
		}
		if body != nil && contentType != "" {
			httpReq.Header.Set("Content-Type", contentType)
		}
		if httpReq.Header.Get("Accept") == "" {
			httpReq.Header.Set("Accept", "application/json")
		}
		if c.UserAgent != "" {
			httpReq.Header.Set("User-Agent", c.UserAgent)
		}
		if !req.NoAuth && c.Token != "" {
			httpReq.Header.Set("Authorization", "Bearer "+c.Token)
		}

		httpResp, err := c.http().Do(httpReq)
		if err != nil {
			return nil, networkError(c.BaseURL, err)
		}
		data, readErr := io.ReadAll(httpResp.Body)
		httpResp.Body.Close()
		if readErr != nil {
			return nil, networkError(c.BaseURL, readErr)
		}
		resp := &Response{Status: httpResp.StatusCode, Header: httpResp.Header, Body: data}
		if resp.Status >= 200 && resp.Status < 300 {
			return resp, nil
		}
		failure := errorFrom(resp)
		if resp.Status == http.StatusTooManyRequests && attempt < c.MaxRateLimitRetries {
			if wait, ok := c.retryWait(resp); ok {
				if c.OnRetry != nil {
					c.OnRetry(wait, attempt+1)
				}
				if err := c.sleep(ctx, wait); err != nil {
					return nil, failure
				}
				continue
			}
		}
		return resp, failure
	}
}

// Get, Post, Put, Patch and Delete are Do for the common cases: a route, a
// JSON body, and where to decode the answer (nil to leave it).

func (c *Client) Get(ctx context.Context, path string, query url.Values, out any) error {
	return c.call(ctx, Request{Method: http.MethodGet, Path: path, Query: query}, out)
}

func (c *Client) Post(ctx context.Context, path string, query url.Values, body, out any) error {
	return c.call(ctx, Request{Method: http.MethodPost, Path: path, Query: query, Body: body}, out)
}

func (c *Client) Put(ctx context.Context, path string, query url.Values, body, out any) error {
	return c.call(ctx, Request{Method: http.MethodPut, Path: path, Query: query, Body: body}, out)
}

func (c *Client) Delete(ctx context.Context, path string, out any) error {
	return c.call(ctx, Request{Method: http.MethodDelete, Path: path}, out)
}

func (c *Client) call(ctx context.Context, req Request, out any) error {
	resp, err := c.Do(ctx, req)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	return resp.JSON(out)
}

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

func (c *Client) sleep(ctx context.Context, wait time.Duration) error {
	if c.Sleep != nil {
		return c.Sleep(ctx, wait)
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// retryWait is how long a 429 says to wait, when that is short enough to
// be worth waiting.
func (c *Client) retryWait(resp *Response) (time.Duration, bool) {
	wait := time.Second
	if header := resp.Header.Get("Retry-After"); header != "" {
		if seconds, err := strconv.Atoi(strings.TrimSpace(header)); err == nil {
			wait = time.Duration(seconds) * time.Second
		} else if at, err := http.ParseTime(header); err == nil {
			wait = time.Until(at)
		}
	}
	if wait < 0 {
		wait = 0
	}
	limit := c.MaxRetryWait
	if limit == 0 {
		limit = 30 * time.Second
	}
	return wait, wait <= limit
}

// Marshal encodes a value as the CLI sends and prints JSON: compact, and
// with <, > and & as they are.
func Marshal(value any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(value); err != nil {
		return nil, fail.Invalidf("cannot encode as JSON: %v", err)
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// Path fills a route's parameters in: Path("/mats/{mat_id}", "mat_id", id).
// Values are escaped, so an id with a slash in it stays one segment.
func Path(route string, pairs ...string) string {
	for i := 0; i+1 < len(pairs); i += 2 {
		route = strings.ReplaceAll(route, "{"+pairs[i]+"}", url.PathEscape(pairs[i+1]))
	}
	return route
}

func networkError(base string, err error) *fail.Error {
	if errors.Is(err, context.DeadlineExceeded) {
		return &fail.Error{Kind: fail.Network, Message: fmt.Sprintf("timed out waiting for %s", base), Retryable: true}
	}
	if errors.Is(err, context.Canceled) {
		return &fail.Error{Kind: fail.Other, Message: "interrupted"}
	}
	var netErr net.Error
	message := err.Error()
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		message = urlErr.Err.Error()
	}
	e := &fail.Error{Kind: fail.Network, Message: fmt.Sprintf("cannot reach %s: %s", base, message), Retryable: true}
	if errors.As(err, &netErr) && netErr.Timeout() {
		e.Message = fmt.Sprintf("timed out waiting for %s", base)
	}
	return e
}

// errorFrom turns a refusal into an error: its kind from the status, its
// message the server's own detail.
func errorFrom(resp *Response) *fail.Error {
	e := &fail.Error{Kind: fail.KindOfStatus(resp.Status), Status: resp.Status}
	var payload struct {
		Detail any `json:"detail"`
	}
	if json.Unmarshal(resp.Body, &payload) == nil && payload.Detail != nil {
		switch detail := payload.Detail.(type) {
		case string:
			e.Message = detail
		case []any:
			e.Message = validationMessage(detail)
			e.Detail = detail
		default:
			encoded, _ := Marshal(detail)
			e.Message = string(encoded)
			e.Detail = detail
		}
	}
	if e.Message == "" {
		// Not the API's own refusal: a proxy's page, or a crash.
		e.Message = fmt.Sprintf("the server answered %d %s", resp.Status, http.StatusText(resp.Status))
		if body := strings.TrimSpace(string(resp.Body)); body != "" && len(body) <= 200 && !strings.HasPrefix(body, "<") {
			e.Message += ": " + body
		}
	}
	switch e.Kind {
	case fail.RateLimited:
		e.Retryable = true
		if after := resp.Header.Get("Retry-After"); after != "" {
			e.Hint = "try again in " + after + " seconds"
		}
	case fail.Network:
		e.Retryable = resp.Status == 502 || resp.Status == 503 || resp.Status == 504
	case fail.Auth:
		e.Hint = "sign in with `battlemat auth login`, or set BATTLEMAT_TOKEN"
	}
	return e
}

// validationMessage is a 422's list of problems as a sentence: where each
// is and what is wrong there.
func validationMessage(items []any) string {
	var parts []string
	for _, item := range items {
		entry, ok := item.(map[string]any)
		if !ok {
			continue
		}
		var where []string
		if loc, ok := entry["loc"].([]any); ok {
			for _, segment := range loc {
				if text := fmt.Sprint(segment); text != "body" && text != "query" && text != "path" {
					where = append(where, text)
				}
			}
		}
		message := fmt.Sprint(entry["msg"])
		if len(where) > 0 {
			message = strings.Join(where, ".") + ": " + message
		}
		parts = append(parts, message)
	}
	if len(parts) == 0 {
		return "the server refused the content"
	}
	return strings.Join(parts, "; ")
}
