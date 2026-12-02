package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	// requestTimeout bounds every call, on top of the deadline of its context.
	requestTimeout = 15 * time.Second
	// maxResponse caps what is read of an answer.
	maxResponse = 4 << 20

	apiPrefix = "/api/v1"
	// monitorsPageSize is the fixed page size of GET /monitors.
	monitorsPageSize = 20
	// maxPages is the backstop against a server that keeps advertising pages.
	maxPages = 100
)

var (
	// errAuth: the token was rejected (HTTP 401).
	errAuth = errors.New("authentication failed: the token was rejected, create a new API token in UptimeSphere (/tokens)")
	// errNoTeam: authenticated, but the account resolves to no team (HTTP 403
	// from the team guard). The token is fine; signing in once in the web
	// interface fixes it.
	errNoTeam = errors.New("UptimeSphere reports no accessible team for this account: sign in once in the web interface")
	// errInvalidReply: the answer is not the JSON this API returns, usually
	// because the address does not point at UptimeSphere (a login page of a
	// reverse proxy, the wrong host).
	errInvalidReply = errors.New("invalid reply: the address does not seem to be an UptimeSphere instance")
	errTooLarge     = errors.New("reply from UptimeSphere is larger than 4 MiB")
)

// noTeamMarker is part of the message the team guard answers with.
const noTeamMarker = "do not have access to any team"

// statusError is an unexpected HTTP status. It carries the number only: a
// response body can hold anything and is never kept.
type statusError struct{ code int }

func (e *statusError) Error() string {
	return "UptimeSphere answered with HTTP " + strconv.Itoa(e.code)
}

// client talks to one UptimeSphere instance with a bearer token. The token
// appears only in the Authorization header, never in an error or a log line.
// The client only ever sends GET: it cannot pause, resume or trigger anything.
type client struct {
	base  string // scheme://host[:port]
	token string
	http  *http.Client
}

func newClient(base, token string, verifyTLS bool) *client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: !verifyTLS} //nolint:gosec // opt-in for self-signed certificates (verify_tls)
	return &client{base: base, token: token, http: &http.Client{
		Timeout:   requestTimeout,
		Transport: tr,
		// A redirect would send the token on to wherever it points.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// get requests apiPrefix+path and returns the decoded JSON object.
func (c *client) get(ctx context.Context, path string, query url.Values) (map[string]any, error) {
	u := c.base + apiPrefix + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, errors.New("invalid request URL")
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		// The *url.Error repeats the URL; the cause is enough.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("request to UptimeSphere failed: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return nil, fmt.Errorf("reading the reply from UptimeSphere failed: %w", err)
	}
	if len(data) > maxResponse {
		return nil, errTooLarge
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return nil, errAuth
	case resp.StatusCode == http.StatusForbidden && noTeam(data):
		return nil, errNoTeam
	case resp.StatusCode >= 300:
		return nil, &statusError{resp.StatusCode}
	}
	var out map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(data), &out); err != nil || out == nil {
		return nil, errInvalidReply
	}
	return out, nil
}

// noTeam reports whether a 403 body is the team guard's {"message": "..."}.
func noTeam(body []byte) bool {
	var m struct {
		Message string `json:"message"`
	}
	return json.Unmarshal(body, &m) == nil && strings.Contains(m.Message, noTeamMarker)
}

// user is GET /user, the probe for the token: it works even for an account
// without a team, which tells "bad token" from "no team".
func (c *client) user(ctx context.Context) error {
	_, err := c.get(ctx, "/user", nil)
	return err
}

// dashboard is GET /dashboard: flat aggregate counters.
func (c *client) dashboard(ctx context.Context) (map[string]any, error) {
	return c.get(ctx, "/dashboard", nil)
}

// page unwraps the double envelope of list endpoints,
// {"data": {"data": [...], "meta": {"last_page": n}}}. lastPage is 0 when the
// meta is missing or unusable.
func page(payload map[string]any) (items []map[string]any, lastPage int, err error) {
	inner, ok := payload["data"].(map[string]any)
	if !ok {
		return nil, 0, errInvalidReply
	}
	list, ok := inner["data"].([]any)
	if !ok {
		return nil, 0, errInvalidReply
	}
	for _, it := range list {
		if m, ok := it.(map[string]any); ok {
			items = append(items, m)
		}
	}
	if meta, ok := inner["meta"].(map[string]any); ok {
		if n, ok := meta["last_page"].(float64); ok && n >= 1 && n == float64(int(n)) {
			lastPage = int(n)
		}
	}
	return items, lastPage, nil
}

// monitors is GET /monitors over every page (20 per page).
func (c *client) monitors(ctx context.Context) ([]map[string]any, error) {
	var all []map[string]any
	for p := 1; p <= maxPages; p++ {
		payload, err := c.get(ctx, "/monitors", url.Values{"page": {strconv.Itoa(p)}})
		if err != nil {
			return nil, err
		}
		items, last, err := page(payload)
		if err != nil {
			return nil, err
		}
		all = append(all, items...)
		if last > 0 {
			if p >= last {
				return all, nil
			}
		} else if len(items) < monitorsPageSize {
			return all, nil // no usable meta: stop at the first short page
		}
	}
	return all, nil
}

// uptime is GET /monitors/{id}/uptime: {"24h": float|null, "7d": ...}. It is
// expensive on the server (ten COUNT queries), so it is only called on the
// slow detail interval.
func (c *client) uptime(ctx context.Context, id int) (map[string]any, error) {
	return c.get(ctx, "/monitors/"+strconv.Itoa(id)+"/uptime", nil)
}

// latestResult is the newest row of GET /monitors/{id}/history, nil if there
// is none. The monitor resource carries no response time.
func (c *client) latestResult(ctx context.Context, id int) (map[string]any, error) {
	payload, err := c.get(ctx, "/monitors/"+strconv.Itoa(id)+"/history", url.Values{"limit": {"1"}})
	if err != nil {
		return nil, err
	}
	items, _, err := page(payload)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, nil
	}
	return items[0], nil
}
