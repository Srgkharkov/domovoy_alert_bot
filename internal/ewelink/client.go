// Package ewelink is a minimal client for the eWeLink (CoolKit) Open API v2.
//
// Authorization is OAuth 2.0 (authorization code): the user signs in on the
// eWeLink page from AuthURL, eWeLink redirects to RedirectURL with ?code=&region=,
// and Exchange trades the code for tokens. Requests without a token are signed
// with "Authorization: Sign base64(HMAC-SHA256(appSecret, body))"; the rest use
// "Authorization: Bearer <accessToken>". The access token lives 30 days and is
// refreshed with the refresh token (60 days) a few days before it expires.
package ewelink

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// AuthPage is the eWeLink OAuth sign-in page.
const AuthPage = "https://c2ccdn.coolkit.cc/oauth/index.html"

// refreshBefore: refresh the access token this long before it expires.
const refreshBefore = 3 * 24 * time.Hour

// ErrNoToken means the account was never authorized.
var ErrNoToken = errors.New("ewelink: no token stored, run `domovoy ewelink auth`")

// Options configure the client.
type Options struct {
	APIURL      string // default regional endpoint, e.g. https://eu-apia.coolkit.cc
	AppID       string
	AppSecret   string
	RedirectURL string // must match the app settings in dev.ewelink.cc
}

// Token is the stored OAuth token pair.
type Token struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	Region       string    `json:"region"` // eu, us, as, cn — selects the API host
	ExpiresAt    time.Time `json:"expires_at"`
}

// Client talks to the eWeLink API. It is safe for concurrent use.
type Client struct {
	opts      Options
	http      *http.Client
	tokenPath string
	now       func() time.Time

	mu    sync.Mutex
	token *Token
}

func NewClient(opts Options, tokenPath string) *Client {
	opts.APIURL = strings.TrimRight(opts.APIURL, "/")
	return &Client{opts: opts, http: &http.Client{Timeout: 15 * time.Second}, tokenPath: tokenPath, now: time.Now}
}

// APIError is a response with a non-zero "error" field.
type APIError struct {
	Path string
	Code int
	Msg  string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("ewelink %s: error %d: %s", e.Path, e.Code, e.Msg)
}

// OAuthState is a value tied to the app secret: the redirect handler accepts
// only callbacks carrying it, so random requests cannot inject a code.
func (c *Client) OAuthState() string {
	mac := hmac.New(sha256.New, []byte(c.opts.AppSecret))
	mac.Write([]byte("domovoy-oauth-state"))
	return hex.EncodeToString(mac.Sum(nil))[:24]
}

// AuthURL returns the link the user opens to grant access.
func (c *Client) AuthURL() string {
	seq := fmt.Sprint(c.now().UnixMilli())
	q := url.Values{
		"clientId":      {c.opts.AppID},
		"seq":           {seq},
		"authorization": {c.signString(c.opts.AppID + "_" + seq)},
		"redirectUrl":   {c.opts.RedirectURL},
		"grantType":     {"authorization_code"},
		"state":         {c.OAuthState()},
		"nonce":         {nonce()},
		"showQRCode":    {"false"},
	}
	return AuthPage + "?" + q.Encode()
}

// Exchange trades an authorization code for tokens and stores them.
// region comes from the redirect (?region=eu).
func (c *Client) Exchange(ctx context.Context, code, region string) (*Token, error) {
	body := map[string]string{"grantType": "authorization_code", "code": code, "redirectUrl": c.opts.RedirectURL}
	var res struct {
		AccessToken   string `json:"accessToken"`
		RefreshToken  string `json:"refreshToken"`
		AtExpiredTime int64  `json:"atExpiredTime"` // unix ms
	}
	if err := c.do(ctx, c.baseURL(region), http.MethodPost, "/v2/user/oauth/token", nil, body, "", &res); err != nil {
		return nil, err
	}
	t := &Token{AccessToken: res.AccessToken, RefreshToken: res.RefreshToken, Region: region,
		ExpiresAt: c.expiry(res.AtExpiredTime)}
	if err := c.saveToken(t); err != nil {
		return nil, err
	}
	return t, nil
}

// expiry converts the API's unix-ms expiry, defaulting to 30 days.
func (c *Client) expiry(ms int64) time.Time {
	if ms > 0 {
		return time.UnixMilli(ms)
	}
	return c.now().Add(30 * 24 * time.Hour)
}

func (c *Client) baseURL(region string) string {
	if region == "" {
		return c.opts.APIURL
	}
	return "https://" + region + "-apia.coolkit.cc"
}

// accessToken returns a valid token, refreshing it when it is close to expiry.
func (c *Client) accessToken(ctx context.Context) (*Token, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token == nil {
		t, err := c.loadToken()
		if err != nil {
			return nil, err
		}
		c.token = t
	}
	if c.now().Add(refreshBefore).Before(c.token.ExpiresAt) {
		return c.token, nil
	}

	var res struct {
		AT string `json:"at"`
		RT string `json:"rt"`
	}
	err := c.do(ctx, c.baseURL(c.token.Region), http.MethodPost, "/v2/user/refresh", nil,
		map[string]string{"rt": c.token.RefreshToken}, c.token.AccessToken, &res)
	if err != nil {
		return nil, fmt.Errorf("refresh token: %w", err)
	}
	t := &Token{AccessToken: res.AT, RefreshToken: res.RT, Region: c.token.Region, ExpiresAt: c.expiry(0)}
	if err := c.saveTokenLocked(t); err != nil {
		return nil, err
	}
	return t, nil
}

// get calls an authorized GET endpoint.
func (c *Client) get(ctx context.Context, path string, query url.Values, out any) error {
	t, err := c.accessToken(ctx)
	if err != nil {
		return err
	}
	return c.do(ctx, c.baseURL(t.Region), http.MethodGet, path, query, nil, t.AccessToken, out)
}

// post calls an authorized POST endpoint.
func (c *Client) post(ctx context.Context, path string, body, out any) error {
	t, err := c.accessToken(ctx)
	if err != nil {
		return err
	}
	return c.do(ctx, c.baseURL(t.Region), http.MethodPost, path, nil, body, t.AccessToken, out)
}

func (c *Client) do(ctx context.Context, base, method, path string, query url.Values, body any, token string, out any) error {
	var raw []byte
	if body != nil {
		var err error
		if raw, err = json.Marshal(body); err != nil {
			return err
		}
	}
	target := base + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CK-Appid", c.opts.AppID)
	req.Header.Set("X-CK-Nonce", nonce())
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	} else {
		req.Header.Set("Authorization", "Sign "+c.signString(string(raw)))
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("ewelink %s: %w", path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("ewelink %s: %w", path, err)
	}
	var env struct {
		Error int             `json:"error"`
		Msg   string          `json:"msg"`
		Data  json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(data, &env); err != nil {
		return fmt.Errorf("ewelink %s: HTTP %d: bad response: %w", path, resp.StatusCode, err)
	}
	if env.Error != 0 {
		return &APIError{Path: path, Code: env.Error, Msg: env.Msg}
	}
	if out == nil || len(env.Data) == 0 {
		return nil
	}
	if err := json.Unmarshal(env.Data, out); err != nil {
		return fmt.Errorf("ewelink %s: decode data: %w", path, err)
	}
	return nil
}

func (c *Client) signString(s string) string {
	mac := hmac.New(sha256.New, []byte(c.opts.AppSecret))
	mac.Write([]byte(s))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func (c *Client) loadToken() (*Token, error) {
	raw, err := os.ReadFile(c.tokenPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoToken
	}
	if err != nil {
		return nil, err
	}
	var t Token
	if err := json.Unmarshal(raw, &t); err != nil {
		return nil, fmt.Errorf("parse %s: %w", c.tokenPath, err)
	}
	return &t, nil
}

func (c *Client) saveToken(t *Token) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.saveTokenLocked(t)
}

// saveTokenLocked writes atomically with 0600 permissions. Caller holds c.mu.
func (c *Client) saveTokenLocked(t *Token) error {
	if err := os.MkdirAll(filepath.Dir(c.tokenPath), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return err
	}
	tmp := c.tokenPath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, c.tokenPath); err != nil {
		return err
	}
	c.token = t
	return nil
}

// nonce returns 8 random alphanumeric characters, as the API expects.
func nonce() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}
