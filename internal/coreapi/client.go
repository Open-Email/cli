// Package coreapi is the typed HTTP client for the openemail-core REST API used
// by the openemail CLI. It carries an arbitrary bearer (a system, account, or
// mailbox principal — set per invocation from the resolved profile), pools
// connections, and retries per core's documented error vocabulary: transport
// errors and 502/503/504 for calls that are safe to replay, plus core's
// pre-commit 503 upload_cleanup_pending for any call.
//
// The transport kernel — request descriptor + single do(), APIError decode with
// Is* predicates, RawPath escaping, buffered-body-before-cancel, re-openable
// streaming bodies — is adapted from the gateway's internal/coreapi, minus the
// per-mailbox gate, circuit breaker, and Observer a short-lived CLI process does
// not need.
package coreapi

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
)

// Config configures the client.
type Config struct {
	BaseURL         string // deployment root, e.g. https://api.open.email
	Token           string // bearer (oek_… or oemp_…); empty = unauthenticated
	UserAgent       string // e.g. openemail-cli/0.1.0
	RequestTimeout  time.Duration
	RetryAttempts   int
	RetryBackoffMin time.Duration
	RetryBackoffMax time.Duration
	HTTPClient      *http.Client // optional override (tests)
}

func (c Config) withDefaults() Config {
	if c.RequestTimeout <= 0 {
		c.RequestTimeout = 30 * time.Second
	}
	if c.RetryAttempts <= 0 {
		c.RetryAttempts = 3
	}
	if c.RetryBackoffMin <= 0 {
		c.RetryBackoffMin = 200 * time.Millisecond
	}
	if c.RetryBackoffMax <= 0 {
		c.RetryBackoffMax = 5 * time.Second
	}
	if c.UserAgent == "" {
		c.UserAgent = "openemail-cli"
	}
	return c
}

// maxJSONBody bounds buffered JSON response bodies (a safety cap).
const maxJSONBody = 64 << 20

// Client is safe for concurrent use.
type Client struct {
	cfg    Config
	base   *url.URL
	hc     *http.Client
	retryP retryPolicy
}

// New builds a Client. It fails only if BaseURL is unparseable/relative; an empty
// Token is allowed (login probes and unauthenticated routes like /health and
// /openapi.json need no bearer).
func New(cfg Config) (*Client, error) {
	cfg = cfg.withDefaults()
	base, err := url.Parse(strings.TrimRight(cfg.BaseURL, "/"))
	if err != nil {
		return nil, fmt.Errorf("coreapi: bad base url %q: %w", cfg.BaseURL, err)
	}
	if base.Scheme == "" || base.Host == "" {
		return nil, fmt.Errorf("coreapi: base url must be absolute, got %q", cfg.BaseURL)
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{
			Transport: &http.Transport{
				Proxy:               http.ProxyFromEnvironment,
				DialContext:         (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
				ForceAttemptHTTP2:   true,
				MaxIdleConns:        16,
				MaxIdleConnsPerHost: 8,
				IdleConnTimeout:     90 * time.Second,
				TLSHandshakeTimeout: 10 * time.Second,
			},
			CheckRedirect: checkRedirect,
		} // per-request timeouts via context, not http.Client.Timeout
	}
	return &Client{
		cfg:    cfg,
		base:   base,
		hc:     hc,
		retryP: retryPolicy{attempts: cfg.RetryAttempts, backoffMin: cfg.RetryBackoffMin, backoffMax: cfg.RetryBackoffMax},
	}, nil
}

// checkRedirect keeps the bearer on the origin it was configured for: a
// redirect may neither leave the host nor downgrade https to http.
func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if len(via) > 0 {
		orig := via[0].URL
		if strings.EqualFold(orig.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
			return fmt.Errorf("coreapi: refusing redirect that downgrades https to %s", req.URL.Scheme)
		}
		if !strings.EqualFold(orig.Host, req.URL.Host) {
			return fmt.Errorf("coreapi: refusing cross-host redirect from %s to %s", orig.Host, req.URL.Host)
		}
	}
	return nil
}

// BaseURL returns the configured deployment root.
func (c *Client) BaseURL() string { return c.base.String() }

// request describes one HTTP call to core (path is relative to /api/v1).
type request struct {
	method string
	path   string // e.g. "/mailboxes/ID/labels"; segments already url.PathEscape'd
	query  url.Values
	body   []byte // JSON body (re-readable across retries)
	// getBody yields a fresh reader per attempt (streaming uploads: send/append),
	// so retries never replay a consumed reader. Mutually exclusive with body.
	getBody     func() (io.ReadCloser, error)
	bodyLen     int64 // Content-Length for streaming
	contentType string
	headers     map[string]string
	timeout     time.Duration // 0 → RequestTimeout
	// idempotent widens retry to transport errors + 502/503/504. GETs, PUT
	// upserts that replay to the same state, and calls made idempotent by an
	// X-Delivery-Id set it; unsafe mutations and guarded (If-Match) writes do not.
	idempotent   bool
	streamResult bool // caller consumes resp.Body; do() returns it open
}

// do executes a request with retry, returning the raw response for the caller to
// decode. On non-2xx it reads the body and returns an *APIError. On a 2xx with
// streamResult it returns the response with Body still open (context alive until
// Close).
func (c *Client) do(ctx context.Context, r request) (*http.Response, error) {
	u := *c.base
	// r.path segments are already percent-escaped; publish as RawPath so
	// URL.String() emits them verbatim. Assigning Path alone would re-escape every
	// '%', double-encoding any address/label/id containing '@', '+', space, '%',
	// or non-ASCII and hitting the wrong resource.
	escaped := c.base.Path + "/api/v1" + r.path
	u.RawPath = escaped
	if dec, err := url.PathUnescape(escaped); err == nil {
		u.Path = dec
	} else {
		u.Path = escaped
	}
	if len(r.query) > 0 {
		u.RawQuery = r.query.Encode()
	}

	timeout := r.timeout
	if timeout <= 0 {
		timeout = c.cfg.RequestTimeout
	}

	var resp *http.Response
	err := c.retryP.do(ctx, func(attempt int) (bool, error) {
		// A streaming download (streamResult) and a streaming upload (getBody) are
		// both bounded by the caller's ctx, not our per-request timeout: a fixed
		// deadline would abort a large transfer partway through purely because it is
		// big — a 50 MB message on a slow uplink can need far longer than the 30s
		// default, and being idempotent it would then retry and fail the same way.
		// Ordinary calls have a small/absent request body and buffer the response
		// within do(), so the timeout correctly spans the whole exchange.
		var reqCtx context.Context
		var cancel context.CancelFunc
		if r.streamResult || r.getBody != nil {
			reqCtx, cancel = context.WithCancel(ctx)
		} else {
			reqCtx, cancel = context.WithTimeout(ctx, timeout)
		}
		var bodyReader io.Reader
		if r.getBody != nil {
			rc, e := r.getBody()
			if e != nil {
				cancel()
				return false, e
			}
			bodyReader = rc
		} else if r.body != nil {
			bodyReader = bytes.NewReader(r.body)
		}
		httpReq, e := http.NewRequestWithContext(reqCtx, r.method, u.String(), bodyReader)
		if e != nil {
			if rc, ok := bodyReader.(io.Closer); ok {
				_ = rc.Close()
			}
			cancel()
			return false, e
		}
		if c.cfg.Token != "" {
			httpReq.Header.Set("Authorization", "Bearer "+c.cfg.Token)
		}
		httpReq.Header.Set("User-Agent", c.cfg.UserAgent)
		httpReq.Header.Set("Accept", "application/json")
		if r.contentType != "" {
			httpReq.Header.Set("Content-Type", r.contentType)
		} else if r.body != nil {
			httpReq.Header.Set("Content-Type", "application/json")
		}
		if r.getBody != nil {
			httpReq.ContentLength = r.bodyLen
		}
		for k, v := range r.headers {
			httpReq.Header.Set(k, v)
		}

		hr, e := c.hc.Do(httpReq)
		if e != nil {
			cancel()
			// Transport error: retry only for idempotent calls.
			return r.idempotent, e
		}

		if hr.StatusCode >= 200 && hr.StatusCode < 300 {
			if r.streamResult {
				hr.Body = &cancelBody{ReadCloser: hr.Body, cancel: cancel}
			} else {
				// Buffer while the request context is alive, then cancel — cancelling
				// first would abort the caller's later read of a large response.
				body, readErr := io.ReadAll(io.LimitReader(hr.Body, maxJSONBody+1))
				hr.Body.Close()
				cancel()
				if readErr != nil {
					return r.idempotent, readErr
				}
				if len(body) > maxJSONBody {
					return false, fmt.Errorf("coreapi: response body exceeds %d bytes", maxJSONBody)
				}
				hr.Body = io.NopCloser(bytes.NewReader(body))
			}
			resp = hr
			return false, nil
		}

		// Non-2xx: read (bounded) body, drain remainder for connection reuse, decode error, decide retry.
		data, _ := io.ReadAll(io.LimitReader(hr.Body, 256<<10))
		_, _ = io.Copy(io.Discard, io.LimitReader(hr.Body, 64<<10))
		hr.Body.Close()
		cancel()
		ae := decodeAPIError(hr.StatusCode, data)
		ae.Method = r.method
		ae.Path = u.Path[len(c.base.Path)+len("/api/v1"):]
		if seconds, err := strconv.Atoi(hr.Header.Get("Retry-After")); err == nil && seconds > 0 {
			ae.RetryAfterSeconds = seconds
		}
		if shouldRetryStatus(hr.StatusCode, ae.Code, r) {
			return true, ae
		}
		return false, ae
	})
	if err != nil {
		c.explainMissingMailStore(ctx, r.path, err)
		return nil, err
	}
	return resp, nil
}

// A mail-route 404 alone cannot distinguish an absent store from a missing
// resource or denied access. Confirm only through the same bearer's identity
// read. Successes and non-mail routes pay no extra request; a failed/unknown
// lookup preserves the original error. This never retries a rejected write.
func (c *Client) explainMissingMailStore(ctx context.Context, path string, err error) {
	ae, ok := asAPIError(err)
	if !ok || ae.Status != http.StatusNotFound || ae.Code != "not_found" || !strings.HasPrefix(path, "/mailboxes/") {
		return
	}
	segment, _, _ := strings.Cut(strings.TrimPrefix(path, "/mailboxes/"), "/")
	id, decodeErr := url.PathUnescape(segment)
	if decodeErr != nil || id == "" {
		return
	}
	// This optional explanation must not extend a failed call indefinitely.
	diagnosticCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	identity, readErr := c.GetIdentity(diagnosticCtx, id)
	if readErr == nil && identity.Facets.Present && identity.Facets.Mail == nil {
		ae.NoMailStore = true
	}
}

// doJSON runs a request expecting a JSON body and decodes into out (may be nil).
func (c *Client) doJSON(ctx context.Context, r request, out any) error {
	resp, err := c.do(ctx, r)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		if errors.Is(err, io.EOF) {
			return nil // empty 2xx body — nothing to decode, not an error
		}
		return fmt.Errorf("coreapi: decode %s %s: %w", r.method, r.path, err)
	}
	return nil
}

// doJSONRaw runs a request, decodes into out (may be nil), AND returns the raw
// response body. Used by delivery/append commands so `--json` can echo core's
// exact response (union shapes with real nulls and duplicate:false) rather than a
// re-marshaled, omitempty-lossy struct.
func (c *Client) doJSONRaw(ctx context.Context, r request, out any) ([]byte, error) {
	data, _, err := c.doJSONStatus(ctx, r, out)
	return data, err
}

// doJSONStatus is doJSONRaw plus the 2xx status code, for the handful of routes
// where the code SELECTS the body shape rather than merely reporting success —
// /submit answers a SendResult at 200/207 and a ScheduledSend at 202. Decoding
// one into the other yields a struct that is quietly, plausibly empty, so those
// callers must branch on the code rather than sniff the fields.
func (c *Client) doJSONStatus(ctx context.Context, r request, out any) ([]byte, int, error) {
	resp, err := c.do(ctx, r)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONBody))
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("coreapi: read %s %s: %w", r.method, r.path, err)
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return data, resp.StatusCode, fmt.Errorf("coreapi: decode %s %s: %w", r.method, r.path, err)
		}
	}
	return data, resp.StatusCode, nil
}

// cancelBody ties context cancel to Body.Close for streamed responses.
type cancelBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *cancelBody) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()
	return err
}

// shouldRetryStatus implements the retry classification. 502/503/504 are all
// temporary, but only retried for calls that are safe to replay: GETs
// (idempotent), DELETEs made idempotent explicitly, or uploads carrying an
// X-Delivery-Id (idempotent). A non-idempotent POST create is NOT retried — a 503
// injected by the edge *after* the write committed (Workers overload, "no
// healthy origin") would otherwise mint a duplicate resource, since directory
// creates carry no idempotency key.
//
// The one exception is 503 upload_cleanup_pending: core answers it before it
// stores anything (src/endpoints/uploads.ts, Retry-After: 1) and documents it
// as "must be retried", so it is safe to replay for any call.
func shouldRetryStatus(status int, code string, r request) bool {
	switch status {
	case 503:
		return r.idempotent || code == "upload_cleanup_pending"
	case 502, 504:
		return r.idempotent
	}
	return false
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("coreapi: marshal: %v", err))
	}
	return b
}

func itoa(n int) string { return strconv.Itoa(n) }

func itoa64(n int64) string { return strconv.FormatInt(n, 10) }

// derefStr flattens a nullable JSON string (a *string field) to "" when null.
func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
