package flaresolverr

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Solution is an exported FlareSolverr browser solution.
type Solution struct {
	URL       string
	Status    int
	Headers   map[string]string
	Body      string
	Cookies   []*http.Cookie
	UserAgent string
}

// RequestOptions customizes a FlareSolverr browser request.
type RequestOptions struct {
	Headers       http.Header
	PostData      []byte
	WaitInSeconds int
}

type sessionRequest struct {
	Cmd           string            `json:"cmd"`
	Session       string            `json:"session,omitempty"`
	URL           string            `json:"url,omitempty"`
	MaxTimeout    int64             `json:"maxTimeout,omitempty"`
	WaitInSeconds int               `json:"waitInSeconds,omitempty"`
	Headers       map[string]string `json:"headers,omitempty"`
	PostData      string            `json:"postData,omitempty"`
}

type sessionEnvelope struct {
	Status   string `json:"status"`
	Message  string `json:"message"`
	Session  string `json:"session"`
	Solution *struct {
		URL       string            `json:"url"`
		Status    int               `json:"status"`
		Headers   map[string]string `json:"headers"`
		Response  string            `json:"response"`
		UserAgent string            `json:"userAgent"`
		Cookies   []struct {
			Name     string `json:"name"`
			Value    string `json:"value"`
			Domain   string `json:"domain"`
			Path     string `json:"path"`
			Expires  int64  `json:"expires"`
			HTTPOnly bool   `json:"httpOnly"`
			Secure   bool   `json:"secure"`
		} `json:"cookies"`
	} `json:"solution"`
}

func (c *Client) doEnvelope(ctx context.Context, payload sessionRequest) (*sessionEnvelope, error) {
	c.mu.RLock()
	httpClient := c.httpClient
	timeout := c.timeout
	c.mu.RUnlock()

	maxTimeout := timeout
	if deadline, ok := ctx.Deadline(); ok {
		// Give FlareSolverr 5s of margin to serialize and return its response before
		// the Go HTTP context expires, so we do not abandon browser work mid-flight.
		remaining := time.Until(deadline) - 5*time.Second
		if remaining < maxTimeout {
			maxTimeout = remaining
		}
	}
	if maxTimeout <= 0 {
		return nil, fmt.Errorf("FlareSolverr request deadline exceeded")
	}
	if payload.MaxTimeout == 0 {
		payload.MaxTimeout = maxTimeout.Milliseconds()
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode FlareSolverr request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create FlareSolverr request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("call FlareSolverr: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("FlareSolverr returned HTTP %d", resp.StatusCode)
	}
	var result sessionEnvelope
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAPIResponseSize)).Decode(&result); err != nil {
		return nil, fmt.Errorf("decode FlareSolverr response: %w", err)
	}
	if !strings.EqualFold(result.Status, "ok") {
		msg := strings.TrimSpace(result.Message)
		if msg == "" {
			msg = "unknown error"
		}
		return nil, fmt.Errorf("FlareSolverr status %q: %s", result.Status, msg)
	}
	return &result, nil
}

func toSolution(raw *sessionEnvelope) (*Solution, error) {
	if raw.Solution == nil {
		return nil, fmt.Errorf("FlareSolverr response has no solution")
	}
	s := raw.Solution
	out := &Solution{
		URL:       s.URL,
		Status:    s.Status,
		Headers:   s.Headers,
		Body:      s.Response,
		UserAgent: s.UserAgent,
		Cookies:   make([]*http.Cookie, 0, len(s.Cookies)),
	}
	for _, item := range s.Cookies {
		cookie := &http.Cookie{
			Name:     item.Name,
			Value:    item.Value,
			Domain:   item.Domain,
			Path:     item.Path,
			HttpOnly: item.HTTPOnly,
			Secure:   item.Secure,
		}
		if item.Expires > 0 {
			cookie.Expires = time.Unix(item.Expires, 0)
		}
		out.Cookies = append(out.Cookies, cookie)
	}
	return out, nil
}

// Do executes a standalone GET or POST request, optionally waiting after load.
func (c *Client) Do(ctx context.Context, method, target string, opts RequestOptions) (*Solution, error) {
	cmd := ""
	switch method {
	case http.MethodGet:
		cmd = "request.get"
	case http.MethodPost:
		cmd = "request.post"
	default:
		return nil, fmt.Errorf("FlareSolverr does not support HTTP method %s", method)
	}
	payload := sessionRequest{
		Cmd:           cmd,
		URL:           target,
		WaitInSeconds: opts.WaitInSeconds,
		Headers:       solverHeaders(opts.Headers),
		PostData:      string(opts.PostData),
	}
	raw, err := c.doEnvelope(ctx, payload)
	if err != nil {
		return nil, err
	}
	return toSolution(raw)
}

// Session is a stateful FlareSolverr browser session that keeps cookies between requests.
type Session struct {
	client *Client
	id     string
	mu     sync.Mutex
	closed bool
}

// NewSession creates a browser session on the FlareSolverr server.
func (c *Client) NewSession(ctx context.Context) (*Session, error) {
	raw, err := c.doEnvelope(ctx, sessionRequest{Cmd: "sessions.create"})
	if err != nil {
		return nil, err
	}
	if raw.Session == "" {
		return nil, fmt.Errorf("FlareSolverr sessions.create returned no session id")
	}
	return &Session{client: c, id: raw.Session}, nil
}

// ID returns the FlareSolverr session identifier.
func (s *Session) ID() string { return s.id }

func (s *Session) do(ctx context.Context, method, target string, opts RequestOptions) (*Solution, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, fmt.Errorf("FlareSolverr session is closed")
	}
	cmd := "request.get"
	if method == http.MethodPost {
		cmd = "request.post"
	} else if method != http.MethodGet {
		return nil, fmt.Errorf("FlareSolverr does not support HTTP method %s", method)
	}
	raw, err := s.client.doEnvelope(ctx, sessionRequest{
		Cmd:           cmd,
		Session:       s.id,
		URL:           target,
		WaitInSeconds: opts.WaitInSeconds,
		Headers:       solverHeaders(opts.Headers),
		PostData:      string(opts.PostData),
	})
	if err != nil {
		return nil, err
	}
	return toSolution(raw)
}

// Get performs a GET inside the browser session.
func (s *Session) Get(ctx context.Context, target string, headers http.Header, waitInSeconds int) (*Solution, error) {
	return s.do(ctx, http.MethodGet, target, RequestOptions{Headers: headers, WaitInSeconds: waitInSeconds})
}

// Post performs a form POST inside the browser session.
func (s *Session) Post(ctx context.Context, target string, headers http.Header, postData []byte, waitInSeconds int) (*Solution, error) {
	return s.do(ctx, http.MethodPost, target, RequestOptions{Headers: headers, PostData: postData, WaitInSeconds: waitInSeconds})
}

// Close destroys the remote browser session. It is safe to call more than once.
func (s *Session) Close(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	_, err := s.client.doEnvelope(ctx, sessionRequest{Cmd: "sessions.destroy", Session: s.id})
	return err
}
