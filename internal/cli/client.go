package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strings"
	"time"
)

type requestOptions struct {
	IdempotencyKey string
	Headers        map[string]string
	NoAuth         bool
}

type Client struct {
	base   *url.URL
	token  string
	http   *http.Client
	caFile string
}

type apiErrorBody struct {
	Code    string          `json:"code"`
	Message string          `json:"message"`
	Details json.RawMessage `json:"details"`
}

type apiErrorEnvelope struct {
	Error     apiErrorBody `json:"error"`
	RequestID RequestID    `json:"request_id"`
}

func NewClient(apiURL, token, caFile string) (*Client, error) {
	return newClient(apiURL, token, caFile, false)
}

func newClient(apiURL, token, caFile string, withJar bool) (*Client, error) {
	apiURL = strings.TrimSpace(apiURL)
	if apiURL == "" {
		return nil, errors.New("API URL is required; run flotilla auth login or set FLOTILLA_API_URL")
	}
	u, err := url.Parse(apiURL)
	if err != nil || u.Host == "" {
		return nil, errors.New("invalid API URL")
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return nil, errors.New("API URL must use https")
	}
	if u.Scheme == "http" && !isLoopbackHost(u.Hostname()) {
		return nil, errors.New("API URL must use https")
	}
	u.RawQuery = ""
	u.Fragment = ""
	u.Path = normalizeAPIPath(u.Path)
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	if caFile != "" {
		pemData, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("read CA file: %w", err)
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if ok := pool.AppendCertsFromPEM(pemData); !ok {
			return nil, errors.New("CA file contains no certificates")
		}
		tr.TLSClientConfig.RootCAs = pool
	}
	hc := &http.Client{Transport: tr}
	if withJar {
		jar, err := cookiejar.New(nil)
		if err != nil {
			return nil, err
		}
		hc.Jar = jar
	}
	return &Client{base: u, token: token, http: hc, caFile: caFile}, nil
}

func normalizeAPIPath(path string) string {
	path = strings.TrimRight(path, "/")
	if path == "" {
		return "/api/v1"
	}
	if strings.HasSuffix(path, "/api/v1") {
		return path
	}
	return path + "/api/v1"
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

func (c *Client) APIURL() string {
	return c.base.String()
}

func (c *Client) origin() string {
	return c.base.Scheme + "://" + c.base.Host
}

func (c *Client) endpoint(path string, query url.Values) string {
	u := *c.base
	u.Path = strings.TrimRight(u.Path, "/") + path
	u.RawQuery = query.Encode()
	return u.String()
}

func newIdempotencyKey() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("cli-%d", time.Now().UnixNano())
	}
	return "cli-" + hex.EncodeToString(b)
}

func isMutation(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func (c *Client) newRequest(ctx context.Context, method, path string, query url.Values, body any, opts requestOptions) (*http.Request, error) {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encode request: %w", err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.endpoint(path, query), reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if !opts.NoAuth && c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	for key, value := range opts.Headers {
		req.Header.Set(key, value)
	}
	if key := strings.TrimSpace(opts.IdempotencyKey); key != "" {
		req.Header.Set("Idempotency-Key", key)
	} else if isMutation(method) {
		req.Header.Set("Idempotency-Key", newIdempotencyKey())
	}
	return req, nil
}

func decodeAPIError(resp *http.Response, body []byte) error {
	var env apiErrorEnvelope
	if len(body) > 0 {
		if err := json.Unmarshal(body, &env); err != nil {
			env = apiErrorEnvelope{}
		}
	}
	reqID := env.RequestID
	if reqID == "" {
		reqID = RequestID(strings.TrimSpace(resp.Header.Get("X-Request-Id")))
	}
	msg := strings.TrimSpace(env.Error.Message)
	if msg == "" {
		text := strings.TrimSpace(string(body))
		if text != "" && len(text) <= 300 && !strings.HasPrefix(text, "{") {
			msg = text
		} else {
			msg = resp.Status
		}
	}
	return &APIError{
		HTTPStatus: resp.StatusCode,
		Code:       env.Error.Code,
		Message:    msg,
		RequestID:  reqID,
		Details:    env.Error.Details,
	}
}

func (c *Client) DoJSON(ctx context.Context, method, path string, query url.Values, body any, opts requestOptions) ([]byte, error) {
	req, err := c.newRequest(ctx, method, path, query, body, opts)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request %s %s: %w", method, path, err)
	}
	defer func() {
		ignoreError(resp.Body.Close())
	}()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode >= 400 {
		return nil, decodeAPIError(resp, data)
	}
	return data, nil
}

func (c *Client) Stream(ctx context.Context, path string, query url.Values, opts requestOptions) (*http.Response, error) {
	opts.Headers = copyHeaders(opts.Headers)
	if opts.Headers == nil {
		opts.Headers = map[string]string{}
	}
	if _, ok := opts.Headers["Accept"]; !ok {
		opts.Headers["Accept"] = "text/event-stream"
	}
	req, err := c.newRequest(ctx, http.MethodGet, path, query, nil, opts)
	if err != nil {
		return nil, err
	}
	for key, value := range opts.Headers {
		req.Header.Set(key, value)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request stream %s: %w", path, err)
	}
	if resp.StatusCode >= 400 {
		defer func() {
			ignoreError(resp.Body.Close())
		}()
		data, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			data = nil
		}
		return nil, decodeAPIError(resp, data)
	}
	return resp, nil
}

func copyHeaders(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (c *Client) ListAll(ctx context.Context, path string, query url.Values, key string, opts requestOptions) ([]json.RawMessage, error) {
	if query == nil {
		query = url.Values{}
	} else {
		query = cloneValues(query)
	}
	items := make([]json.RawMessage, 0)
	for {
		data, err := c.DoJSON(ctx, http.MethodGet, path, query, nil, opts)
		if err != nil {
			return nil, err
		}
		var envelope map[string]json.RawMessage
		if err := json.Unmarshal(data, &envelope); err != nil {
			return nil, fmt.Errorf("decode list response: %w", err)
		}
		rawItems, ok := envelope[key]
		if !ok {
			return nil, fmt.Errorf("list response missing %q", key)
		}
		var page []json.RawMessage
		if err := json.Unmarshal(rawItems, &page); err != nil {
			return nil, fmt.Errorf("decode list items: %w", err)
		}
		items = append(items, page...)
		next := ""
		if rawNext, ok := envelope["next_cursor"]; ok {
			if err := json.Unmarshal(rawNext, &next); err != nil {
				return nil, fmt.Errorf("decode next cursor: %w", err)
			}
		}
		if next == "" {
			return items, nil
		}
		if query.Get("cursor") == next {
			return nil, errors.New("pagination cursor did not advance")
		}
		query.Set("cursor", next)
	}
}

func cloneValues(in url.Values) url.Values {
	out := make(url.Values, len(in))
	for k, v := range in {
		out[k] = append([]string(nil), v...)
	}
	return out
}
