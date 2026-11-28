// Package connectlife is a minimal client for the Hisense ConnectLife cloud
// (Hisense, Gorenje, ASKO appliances).
//
// There is no public developer API: this follows the community library
// github.com/oyvindwe/connectlife (MIT), which mirrors what the mobile app does.
// The constants below (Gigya API key, OAuth client, gateway app ID/secret and
// public key) belong to the ConnectLife app and are published in that library.
// The API may change without notice.
//
// Login: Gigya accounts.login (email + password) → accounts.getJWT →
// oauth.hijuconn.com/oauth/authorize (code) → /oauth/token. Gateway requests
// carry the access token and are signed: sha256 over the sorted parameters
// plus a suffix, encrypted with the gateway RSA public key.
package connectlife

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	gigyaAPIKey   = "4_yhTWQmHFpZkQZDSV1uV-_A"
	gigyaLogin    = "https://accounts.eu1.gigya.com/accounts.login"
	gigyaJWT      = "https://accounts.eu1.gigya.com/accounts.getJWT"
	oauthAuthURL  = "https://oauth.hijuconn.com/oauth/authorize"
	oauthTokenURL = "https://oauth.hijuconn.com/oauth/token"
	oauthClientID = "5065059336212"
	oauthSecret   = "07swfKgvJhC3ydOUS9YV_SwVz0i4LKqlOLGNUukYHVMsJRF1b-iWeUGcNlXyYCeK"
	oauthRedirect = "https://api.connectlife.io/swagger/oauth2-redirect.html"

	gatewayBase       = "https://clife-eu-gateway.hijuconn.com"
	gatewayAppID      = "47110565134383"
	gatewayAppSecret  = "yOzhz6junYno-nmULM3Wr7PU_dpSZN22ZdluvVWZ4uW5ZwwG8fIGCHTbrhcnU-iv"
	gatewaySignSuffix = "D9519A4B756946F081B7BB5B5E8D1197"

	codeInvalidToken   = 100026
	codeRandStrFailed  = 101005
	gigyaTermsPending  = 206001
	tokenRenewEarly    = 90 * time.Second
	userAgent          = "domovoy-alert-bot"
	gatewayPublicKeyPE = `-----BEGIN PUBLIC KEY-----
MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAyyWrNG6q475HIHu7sMVu
vHof6vlgPeixmxa4EL/UsvVvHPz33NnWoQetQqit9TBNzUjMXw0KlY9PXM4iqHUU
U+dSyNDq1jZWIiJ2C2FccppswJtIKL3NRMFvT9PFh6NlP/4FUcQKojgKFbF7Kacc
JPKYHlwaO7qgoIjLxAHlSOXGpucJcOkPzT2EqsSVnW8sn8kenvNmghXDayhgxsh6
AyxK4kehJplEnmX/iYCfNoFXknGcLqFWYccgBz3fybvx30C/0IgU1980L8QsUAv5
esZmN8ugnbRgLRxKRlkQQLxQAiZMZdKTAx665YflT3YMHJvEFE8c2XFgoxHzSMc4
BwIDAQAB
-----END PUBLIC KEY-----`
)

var gatewayKey = mustParseKey(gatewayPublicKeyPE)

func mustParseKey(p string) *rsa.PublicKey {
	block, _ := pem.Decode([]byte(p))
	k, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		panic(err)
	}
	return k.(*rsa.PublicKey)
}

// Error is a failed ConnectLife request.
type Error struct {
	Endpoint string
	Code     int
	Msg      string
}

func (e *Error) Error() string {
	return fmt.Sprintf("connectlife %s: code %d: %s", e.Endpoint, e.Code, e.Msg)
}

// codeDeviceOffline: the cloud has no connection to the appliance.
const codeDeviceOffline = 5

// IsOffline reports whether err says the appliance is not connected to the cloud.
func IsOffline(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == codeDeviceOffline
}

// ErrTermsNotAccepted: the account must accept updated terms in the app.
var ErrTermsNotAccepted = errors.New("connectlife: accept the updated terms in the ConnectLife app, then retry")

// Client talks to ConnectLife. Tokens live in memory; after a restart the
// client logs in again with the password. It is safe for concurrent use.
type Client struct {
	username, password string
	http               *http.Client
	gateway            string // overridable in tests
	urls               map[string]string
	now                func() time.Time

	mu        sync.Mutex
	token     string
	expires   time.Time
	refresh   string
	refreshBy time.Time // zero = unknown
}

func NewClient(username, password string) *Client {
	return &Client{
		username: username, password: password,
		http:    &http.Client{Timeout: 30 * time.Second},
		gateway: gatewayBase,
		urls: map[string]string{
			"login": gigyaLogin, "jwt": gigyaJWT, "authorize": oauthAuthURL, "token": oauthTokenURL,
		},
		now: time.Now,
	}
}

// accessToken returns a valid token: cached, refreshed, or from a new login.
func (c *Client) accessToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if c.token != "" && now.Before(c.expires) {
		return c.token, nil
	}
	if c.refresh != "" && (c.refreshBy.IsZero() || now.Before(c.refreshBy)) {
		err := c.tokenRequest(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {c.refresh}})
		if err == nil {
			return c.token, nil
		}
		// Fall through to a full login.
	}
	if err := c.login(ctx); err != nil {
		return "", err
	}
	return c.token, nil
}

// invalidate forces a new login on the next request.
func (c *Client) invalidate() {
	c.mu.Lock()
	c.token, c.refresh = "", ""
	c.mu.Unlock()
}

// login runs the full password flow. Caller holds c.mu.
func (c *Client) login(ctx context.Context) error {
	var login struct {
		ErrorCode    int    `json:"errorCode"`
		ErrorMessage string `json:"errorMessage"`
		ErrorDetails string `json:"errorDetails"`
		UID          string `json:"UID"`
		SessionInfo  struct {
			CookieValue string `json:"cookieValue"`
		} `json:"sessionInfo"`
	}
	form := url.Values{"loginID": {c.username}, "password": {c.password}, "APIKey": {gigyaAPIKey}}
	if err := c.postForm(ctx, c.urls["login"], form, &login); err != nil {
		return err
	}
	if login.ErrorCode == gigyaTermsPending {
		return ErrTermsNotAccepted
	}
	if login.ErrorCode != 0 || login.SessionInfo.CookieValue == "" {
		return &Error{Endpoint: "login", Code: login.ErrorCode, Msg: strings.TrimSpace(login.ErrorMessage + " " + login.ErrorDetails)}
	}

	var jwt struct {
		IDToken string `json:"id_token"`
	}
	if err := c.postForm(ctx, c.urls["jwt"], url.Values{"APIKey": {gigyaAPIKey}, "login_token": {login.SessionInfo.CookieValue}}, &jwt); err != nil {
		return err
	}
	if jwt.IDToken == "" {
		return &Error{Endpoint: "getJWT", Msg: "no id_token"}
	}

	var auth struct {
		Code string `json:"code"`
	}
	body := map[string]string{
		"client_id": oauthClientID, "redirect_uri": oauthRedirect, "idToken": jwt.IDToken,
		"response_type": "code", "thirdType": "CDC", "thirdClientId": login.UID,
	}
	if err := c.postJSON(ctx, c.urls["authorize"], body, &auth); err != nil {
		return err
	}
	if auth.Code == "" {
		return &Error{Endpoint: "authorize", Msg: "no code"}
	}
	return c.tokenRequest(ctx, url.Values{"grant_type": {"authorization_code"}, "code": {auth.Code}})
}

// tokenRequest calls /oauth/token and stores the result. Caller holds c.mu.
func (c *Client) tokenRequest(ctx context.Context, form url.Values) error {
	form.Set("client_id", oauthClientID)
	form.Set("client_secret", oauthSecret)
	form.Set("redirect_uri", oauthRedirect)
	var res struct {
		AccessToken  string          `json:"access_token"`
		ExpiresIn    json.Number     `json:"expires_in"`
		RefreshToken string          `json:"refresh_token"`
		RefreshBy    json.RawMessage `json:"refreshTokenExpiredTime"`
	}
	if err := c.postForm(ctx, c.urls["token"], form, &res); err != nil {
		return err
	}
	secs, err := res.ExpiresIn.Int64()
	if res.AccessToken == "" || err != nil {
		return &Error{Endpoint: "token", Msg: "no access_token"}
	}
	c.token = res.AccessToken
	c.expires = c.now().Add(time.Duration(secs)*time.Second - tokenRenewEarly)
	if res.RefreshToken != "" {
		c.refresh = res.RefreshToken
	}
	var ms json.Number
	if json.Unmarshal(res.RefreshBy, &ms) == nil {
		if v, err := ms.Int64(); err == nil && v > 0 {
			c.refreshBy = time.UnixMilli(v)
		}
	}
	return nil
}

func (c *Client) postForm(ctx context.Context, endpoint string, form url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return c.send(req, out)
}

func (c *Client) postJSON(ctx context.Context, endpoint string, body, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	return c.send(req, out)
}

func (c *Client) send(req *http.Request, out any) error {
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("connectlife %s: %w", req.URL.Path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return fmt.Errorf("connectlife %s: %w", req.URL.Path, err)
	}
	if resp.StatusCode != http.StatusOK {
		// Bodies may echo request data; keep them out of the error.
		return &Error{Endpoint: req.URL.Path, Code: resp.StatusCode, Msg: "HTTP " + resp.Status}
	}
	// The content type is not reliable; always decode JSON.
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("connectlife %s: bad JSON: %w", req.URL.Path, err)
	}
	return nil
}

// gateway calls a HijuConn gateway endpoint and returns its "response" object.
// It retries once with a fresh login (invalid token) or a fresh nonce.
func (c *Client) gatewayCall(ctx context.Context, method, path string, payload map[string]any) (json.RawMessage, error) {
	for attempt := 0; ; attempt++ {
		tok, err := c.accessToken(ctx)
		if err != nil {
			return nil, err
		}
		res, code, msg, err := c.gatewayOnce(ctx, method, path, tok, payload)
		if err != nil {
			return nil, err
		}
		if code == 0 {
			return res, nil
		}
		if attempt == 0 && (code == codeInvalidToken || code == codeRandStrFailed) {
			if code == codeInvalidToken {
				c.invalidate()
			}
			continue
		}
		return nil, &Error{Endpoint: path, Code: code, Msg: msg}
	}
}

func (c *Client) gatewayOnce(ctx context.Context, method, path, token string, payload map[string]any) (json.RawMessage, int, string, error) {
	params := map[string]any{
		"accessToken": token,
		"appId":       gatewayAppID,
		"appSecret":   gatewayAppSecret,
		"languageId":  "12",
		"randStr":     randHex(16),
		"timeStamp":   fmt.Sprint(c.now().UnixMilli()),
		"timezone":    "1.0",
		"version":     "5.0",
	}
	for k, v := range payload {
		params[k] = v
	}
	sign, err := signGateway(params)
	if err != nil {
		return nil, 0, "", err
	}
	params["sign"] = sign

	var req *http.Request
	if method == http.MethodGet {
		q := url.Values{}
		for k, v := range params {
			q.Set(k, fmt.Sprint(v))
		}
		req, err = http.NewRequestWithContext(ctx, method, c.gateway+path+"?"+q.Encode(), nil)
	} else {
		var raw []byte
		if raw, err = json.Marshal(params); err != nil {
			return nil, 0, "", err
		}
		req, err = http.NewRequestWithContext(ctx, method, c.gateway+path, bytes.NewReader(raw))
		if req != nil {
			req.Header.Set("Content-Type", "application/json")
		}
	}
	if err != nil {
		return nil, 0, "", err
	}
	var env struct {
		Response json.RawMessage `json:"response"`
	}
	if err := c.send(req, &env); err != nil {
		return nil, 0, "", err
	}
	var head struct {
		ResultCode json.Number `json:"resultCode"`
		ErrorCode  json.Number `json:"errorCode"`
		ErrorDesc  string      `json:"errorDesc"`
	}
	if err := json.Unmarshal(env.Response, &head); err != nil {
		return nil, 0, "", fmt.Errorf("connectlife %s: missing response: %w", path, err)
	}
	if rc, _ := head.ResultCode.Int64(); head.ResultCode == "" || rc == 0 {
		return env.Response, 0, "", nil
	}
	code, _ := head.ErrorCode.Int64()
	if code == 0 {
		code = -1
	}
	return nil, int(code), head.ErrorDesc, nil
}

// signGateway: base64(RSA-PKCS1v15(sha256("k1=v1&k2=v2..." + suffix))), keys
// sorted, nested values as compact JSON.
func signGateway(params map[string]any) (string, error) {
	keys := make([]string, 0, len(params))
	for k := range params {
		if k != "sign" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		v := params[k]
		var s string
		switch v.(type) {
		case map[string]any, map[string]string, []any:
			b, err := json.Marshal(v)
			if err != nil {
				return "", err
			}
			s = string(b)
		default:
			s = fmt.Sprint(v)
		}
		parts = append(parts, k+"="+s)
	}
	digest := sha256.Sum256([]byte(strings.Join(parts, "&") + gatewaySignSuffix))
	enc, err := rsa.EncryptPKCS1v15(rand.Reader, gatewayKey, digest[:])
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(enc), nil
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
