package tailscale

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

const secret = "tskey-client-kTest-abcdefgh"

func fakeAPI(t *testing.T) (Client, *[]string) {
	t.Helper()
	var calls []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		calls = append(calls, r.Method+" "+r.URL.Path)
		if r.URL.Path == "/api/v2/oauth/token" {
			r.Body = io.NopCloser(strings.NewReader(string(b)))
			if r.PostFormValue("client_secret") != secret || r.PostFormValue("client_id") == "" || r.PostFormValue("grant_type") != "client_credentials" {
				w.WriteHeader(401)
				fmt.Fprint(w, `{"message":"API token invalid"}`)
				return
			}
			fmt.Fprint(w, `{"access_token":"tok-1","scope":"auth_keys","expires_in":3600}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer tok-1" {
			w.WriteHeader(403)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /api/v2/tailnet/-/keys":
			var got, want any
			_ = json.Unmarshal(b, &got)
			_ = json.Unmarshal([]byte(`{"capabilities":{"devices":{"create":{"reusable":false,"ephemeral":false,
				"preauthorized":true,"tags":["tag:sandbox"]}}},"expirySeconds":600,"description":"dev"}`), &want)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("key request %s", b)
			}
			fmt.Fprint(w, `{"key":"tskey-auth-one"}`)
		case "GET /api/v2/tailnet/-/devices":
			fmt.Fprint(w, `{"devices":[{"nodeId":"n1","name":"a.x.ts.net","tags":["tag:sandbox"],"connectedToControl":false,"lastSeen":"2026-12-01T00:00:00Z"}]}`)
		case "DELETE /api/v2/device/n1":
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(s.Close)
	return Client{Secret: secret, BaseURL: s.URL}, &calls
}

func TestClient(t *testing.T) {
	c, _ := fakeAPI(t)
	ctx := context.Background()
	tok, err := c.Token(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if s := fmt.Sprintf("%v %+v %#v %s", tok, tok, tok, tok); strings.Contains(s, "tok-1") {
		t.Errorf("the token prints: %s", s)
	}
	if k, err := c.CreateAuthKey(ctx, tok, "dev"); err != nil || k != "tskey-auth-one" {
		t.Errorf("key %q, %v", k, err)
	}
	ds, err := c.Devices(ctx, tok)
	if err != nil || len(ds) != 1 || ds[0].ID != "n1" || ds[0].Connected == nil {
		t.Errorf("devices %+v, %v", ds, err)
	}
	if err := c.DeleteDevice(ctx, tok, "n1"); err != nil {
		t.Error(err)
	}
	if err := c.DeleteDevice(ctx, tok, "gone"); err == nil {
		t.Error("deleting a missing device worked")
	}
}

// An error says what the API said, and never the secret.
func TestClientError(t *testing.T) {
	c, _ := fakeAPI(t)
	c.Secret = "tskey-client-wrong-secretpart"
	_, err := c.Token(context.Background())
	if err == nil || !strings.Contains(err.Error(), "API token invalid") || strings.Contains(err.Error(), "secretpart") {
		t.Errorf("%v", err)
	}
}

// Only a sandbox's device, known to be offline for longer than the idle
// time, is idle.
func TestIdle(t *testing.T) {
	now := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	on, off := true, false
	old, recent := "2026-12-01T00:00:00Z", "2026-12-30T00:00:00Z"
	sandbox := []string{Tag}
	for name, tc := range map[string]struct {
		d    Device
		want bool
	}{
		"idle sandbox":        {Device{ID: "1", Tags: sandbox, Connected: &off, LastSeen: old}, true},
		"seen recently":       {Device{ID: "1", Tags: sandbox, Connected: &off, LastSeen: recent}, false},
		"online":              {Device{ID: "1", Tags: sandbox, Connected: &on, LastSeen: old}, false},
		"online or not?":      {Device{ID: "1", Tags: sandbox, LastSeen: old}, false},
		"last seen unknown":   {Device{ID: "1", Tags: sandbox, Connected: &off}, false},
		"last seen garbled":   {Device{ID: "1", Tags: sandbox, Connected: &off, LastSeen: "?"}, false},
		"last seen zero time": {Device{ID: "1", Tags: sandbox, Connected: &off, LastSeen: "0001-01-01T00:00:00Z"}, false},
		"the phone":           {Device{ID: "1", Connected: &off, LastSeen: old}, false},
		"another tag":         {Device{ID: "1", Tags: []string{"tag:server"}, Connected: &off, LastSeen: old}, false},
		"no ID":               {Device{Tags: sandbox, Connected: &off, LastSeen: old}, false},
	} {
		if _, ok := tc.d.Idle(now, 7*24*time.Hour); ok != tc.want {
			t.Errorf("%s: idle %v", name, ok)
		}
	}
}
