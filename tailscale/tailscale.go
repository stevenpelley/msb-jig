// Package tailscale is the harness's client of Tailscale's API, for the
// host: with an OAuth client's secret it makes the one-use auth keys that
// sandboxes join the tailnet with, and lists and deletes their devices. The
// secret, the access tokens and the keys stay on the host
// (docs/tailscale.md).
package tailscale

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Tag is what every sandbox's device carries. The tailnet's policy is
// written for it.
const Tag = "tag:sandbox"

// The scopes of the two OAuth clients.
const (
	ScopeAuthKeys = "auth_keys"
	ScopeDevices  = "devices:core"
)

// KeyLife is how long an unused auth key lasts.
const KeyLife = 10 * time.Minute

// Client calls the API as an OAuth client.
type Client struct {
	Secret string // the OAuth client's (tskey-client-…)
	// BaseURL and HTTP are for the tests; empty: Tailscale's API.
	BaseURL string
	HTTP    *http.Client
}

// Token is an access token, which lasts an hour.
type Token struct {
	value string
	// Scopes are the token's, if the answer names them.
	Scopes []string
}

// String keeps the token out of anything that prints it.
func (Token) String() string { return "(access token)" }

// GoString is String, for %#v.
func (Token) GoString() string { return "(access token)" }

// Token exchanges the client's secret for an access token.
func (c Client) Token(ctx context.Context) (Token, error) {
	// The secret names its client: Tailscale ignores client_id, but OAuth
	// requires one (its own CLI sends a placeholder too).
	form := url.Values{"grant_type": {"client_credentials"}, "client_id": {"msb-jig"}, "client_secret": {c.Secret}}
	req, err := c.request(ctx, http.MethodPost, "/api/v2/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return Token{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var t struct {
		AccessToken string `json:"access_token"`
		Scope       string `json:"scope"`
	}
	if err := c.do(req, &t); err != nil {
		return Token{}, fmt.Errorf("getting an access token: %w", err)
	}
	if t.AccessToken == "" {
		return Token{}, errors.New("getting an access token: none in the answer")
	}
	return Token{value: t.AccessToken, Scopes: strings.Fields(t.Scope)}, nil
}

// CreateAuthKey makes an auth key for one sandbox: it works once, within
// KeyLife, for a device that is tagged Tag, already approved, and stays in
// the tailnet when it's offline.
func (c Client) CreateAuthKey(ctx context.Context, t Token, description string) (string, error) {
	var body struct {
		Capabilities struct {
			Devices struct {
				Create struct {
					Reusable      bool     `json:"reusable"`
					Ephemeral     bool     `json:"ephemeral"`
					Preauthorized bool     `json:"preauthorized"`
					Tags          []string `json:"tags"`
				} `json:"create"`
			} `json:"devices"`
		} `json:"capabilities"`
		ExpirySeconds int64  `json:"expirySeconds"`
		Description   string `json:"description"`
	}
	create := &body.Capabilities.Devices.Create
	create.Preauthorized, create.Tags = true, []string{Tag}
	body.ExpirySeconds, body.Description = int64(KeyLife/time.Second), description
	b, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	req, err := c.request(ctx, http.MethodPost, "/api/v2/tailnet/-/keys", bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+t.value)
	var k struct {
		Key string `json:"key"`
	}
	if err := c.do(req, &k); err != nil {
		return "", fmt.Errorf("creating an auth key tagged %s: %w", Tag, err)
	}
	if k.Key == "" {
		return "", errors.New("creating an auth key: none in the answer")
	}
	return k.Key, nil
}

// Device is a device of the tailnet, as the API lists it.
type Device struct {
	ID       string   `json:"nodeId"`
	Name     string   `json:"name"` // its full MagicDNS name
	Hostname string   `json:"hostname"`
	Tags     []string `json:"tags"`
	// Connected is whether the device is connected to Tailscale's control
	// servers now; nil if the answer doesn't say.
	Connected *bool `json:"connectedToControl"`
	// LastSeen is empty while it's connected.
	LastSeen string `json:"lastSeen"`
}

// Idle reports whether d is a sandbox's device that has been offline for
// longer than idle, and since when. Anything the API leaves unclear counts
// as in use: this filter may be all that keeps prune from another device.
func (d Device) Idle(now time.Time, idle time.Duration) (since time.Time, ok bool) {
	if d.ID == "" || !slices.Contains(d.Tags, Tag) || d.Connected == nil || *d.Connected {
		return time.Time{}, false
	}
	since, err := time.Parse(time.RFC3339, d.LastSeen)
	if err != nil || since.IsZero() || now.Sub(since) <= idle {
		return time.Time{}, false
	}
	return since, true
}

// Devices lists the tailnet's devices.
func (c Client) Devices(ctx context.Context, t Token) ([]Device, error) {
	req, err := c.request(ctx, http.MethodGet, "/api/v2/tailnet/-/devices", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+t.value)
	var l struct {
		Devices []Device `json:"devices"`
	}
	if err := c.do(req, &l); err != nil {
		return nil, fmt.Errorf("listing devices: %w", err)
	}
	return l.Devices, nil
}

// DeleteDevice removes a device from the tailnet.
func (c Client) DeleteDevice(ctx context.Context, t Token, id string) error {
	req, err := c.request(ctx, http.MethodDelete, "/api/v2/device/"+url.PathEscape(id), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+t.value)
	return c.do(req, nil)
}

func (c Client) request(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	base := c.BaseURL
	if base == "" {
		base = "https://api.tailscale.com"
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	return req, nil
}

// defaultHTTP follows no redirects: the API has none, and one must not carry a credential away.
var defaultHTTP = &http.Client{Timeout: 30 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// do sends req and decodes the answer into v, if any. An error has the
// API's message, never the request's body or headers.
func (c Client) do(req *http.Request, v any) error {
	h := c.HTTP
	if h == nil {
		h = defaultHTTP
	}
	resp, err := h.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		var m struct {
			Message string `json:"message"`
			Error   string `json:"error_description"`
		}
		_ = json.Unmarshal(b, &m)
		if m.Message == "" {
			m.Message = m.Error
		}
		if m.Message != "" {
			return fmt.Errorf("Tailscale's API: %s: %s", resp.Status, m.Message)
		}
		return fmt.Errorf("Tailscale's API: %s", resp.Status)
	}
	if v == nil {
		return nil
	}
	if err := json.Unmarshal(b, v); err != nil {
		return errors.New("Tailscale's API: the answer isn't the JSON expected")
	}
	return nil
}
