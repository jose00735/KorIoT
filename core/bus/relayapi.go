package bus

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// RelayAPI is a relay's management API (EMQX 5: Serverless, Dedicated or
// self-hosted). With it the hub makes one login per family phone, allowed
// only that phone's own topics, and deletes it when the phone is removed:
// the hub's own login never leaves the hub.
type RelayAPI struct {
	URL    string `json:"url"`              // https://xxxx.ala.eu-central-1.emqxsl.com:8443/api/v5
	AppID  string `json:"app_id"`           // the deployment's API key
	Secret string `json:"secret,omitempty"` // its secret (never sent back to the UI)
	// Rotated: the hub already gave its own login a new password through the
	// API, so the one family phones received before 0.17 no longer works.
	Rotated bool `json:"rotated,omitempty"`
}

// NormalizeAPI accepts what people paste: "host", "host:8443",
// "https://host:8443/api/v5/".
func NormalizeAPI(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return s
	}
	p := strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(p, "/api/v5") {
		p += "/api/v5"
	}
	if u.Port() == "" && u.Scheme == "https" && strings.HasSuffix(u.Hostname(), ".emqxsl.com") {
		u.Host = u.Hostname() + ":8443"
	}
	u.Path = p
	return u.String()
}

var relayHTTP = &http.Client{Timeout: 12 * time.Second}

type apiError struct {
	Status int
	Code   string
	Msg    string
}

func (e *apiError) Error() string {
	switch e.Status {
	case 401, 403:
		return "the relay refused the API key (check the App ID and secret)"
	}
	if e.Msg != "" {
		return fmt.Sprintf("relay API: %s (%d)", e.Msg, e.Status)
	}
	return fmt.Sprintf("relay API answered %d", e.Status)
}

func apiStatus(err error) int {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae.Status
	}
	return 0
}

func (a RelayAPI) do(ctx context.Context, method, path string, body any) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(a.URL, "/")+path, rd)
	if err != nil {
		return err
	}
	req.SetBasicAuth(a.AppID, a.Secret)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := relayHTTP.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("can't reach the relay API: %w", err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode >= 300 {
		var e struct{ Code, Message string }
		json.Unmarshal(data, &e)
		return &apiError{Status: res.StatusCode, Code: e.Code, Msg: e.Message}
	}
	return nil
}

const (
	apiUsers = "/authentication/password_based:built_in_database/users"
	apiRules = "/authorization/sources/built_in_database/rules/users"
)

// Check proves the key works.
func (a RelayAPI) Check(ctx context.Context) error {
	if a.URL == "" || a.AppID == "" || a.Secret == "" {
		return errors.New("the relay API needs its address, App ID and secret")
	}
	return a.do(ctx, "GET", apiUsers+"?limit=1", nil)
}

// SetPassword changes a login's password (the hub's own, once).
func (a RelayAPI) SetPassword(ctx context.Context, user, pass string) error {
	return a.do(ctx, "PUT", apiUsers+"/"+url.PathEscape(user), map[string]any{"password": pass})
}

// aclRule is one EMQX built-in-database authorization rule.
type aclRule struct {
	Topic      string `json:"topic"`
	Permission string `json:"permission"`
	Action     string `json:"action"`
}

// PhoneLogin makes (or remakes) a family phone's login: it may publish and
// subscribe under its own host topics and nothing else.
func (a RelayAPI) PhoneLogin(ctx context.Context, user, pass, prefix string) error {
	err := a.do(ctx, "POST", apiUsers, map[string]any{"user_id": user, "password": pass, "is_superuser": false})
	if apiStatus(err) == http.StatusConflict {
		err = a.SetPassword(ctx, user, pass)
	}
	if err != nil {
		return err
	}
	rules := []aclRule{{Topic: prefix + "#", Permission: "allow", Action: "all"}, {Topic: "#", Permission: "deny", Action: "all"}}
	err = a.do(ctx, "POST", apiRules, []map[string]any{{"username": user, "rules": rules}})
	if apiStatus(err) == http.StatusConflict {
		err = a.do(ctx, "PUT", apiRules+"/"+url.PathEscape(user), map[string]any{"username": user, "rules": rules})
	}
	return err
}

// DropLogin deletes a phone's login and its rules (already gone is fine).
func (a RelayAPI) DropLogin(ctx context.Context, user string) error {
	err := a.do(ctx, "DELETE", apiUsers+"/"+url.PathEscape(user), nil)
	if err != nil && apiStatus(err) != http.StatusNotFound {
		return err
	}
	err = a.do(ctx, "DELETE", apiRules+"/"+url.PathEscape(user), nil)
	if err != nil && apiStatus(err) != http.StatusNotFound {
		return err
	}
	return nil
}

func randPass() string {
	b := make([]byte, 18)
	rand.Read(b)
	return hex.EncodeToString(b)
}
