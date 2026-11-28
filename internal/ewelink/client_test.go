package ewelink

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const appID, secret = "app", "s3cret"

func TestAuthURLSigned(t *testing.T) {
	c := NewClient(Options{AppID: appID, AppSecret: secret, RedirectURL: "https://x/ewelink/oauth"}, "")
	u, err := url.Parse(c.AuthURL())
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(appID + "_" + q.Get("seq")))
	if q.Get("authorization") != base64.StdEncoding.EncodeToString(mac.Sum(nil)) {
		t.Error("bad authorization signature")
	}
	if q.Get("state") != c.OAuthState() || q.Get("redirectUrl") != "https://x/ewelink/oauth" || len(q.Get("nonce")) != 8 {
		t.Errorf("unexpected query: %v", q)
	}
}

// fakeAPI checks the Sign header on the token request and serves devices.
func fakeAPI(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		reply := func(data any) { _ = json.NewEncoder(w).Encode(map[string]any{"error": 0, "data": data}) }
		switch r.URL.Path {
		case "/v2/user/oauth/token":
			mac := hmac.New(sha256.New, []byte(secret))
			mac.Write(body)
			if r.Header.Get("Authorization") != "Sign "+base64.StdEncoding.EncodeToString(mac.Sum(nil)) {
				t.Error("bad Sign header")
			}
			reply(map[string]any{"accessToken": "at1", "refreshToken": "rt1",
				"atExpiredTime": time.Now().Add(30 * 24 * time.Hour).UnixMilli()})
		case "/v2/device/thing":
			if r.Header.Get("Authorization") != "Bearer at1" {
				_ = json.NewEncoder(w).Encode(map[string]any{"error": 401, "msg": "token"})
				return
			}
			reply(map[string]any{"thingList": []any{
				map[string]any{"itemType": 1, "itemData": map[string]any{
					"deviceid": "d1", "name": "Бойлер", "online": true,
					"family": map[string]any{"familyid": "f1"}, "params": map[string]any{"switch": "on"}}},
				map[string]any{"itemType": 3, "itemData": map[string]any{"name": "group"}},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestOAuthHandlerExchangesAndStores(t *testing.T) {
	srv := fakeAPI(t)
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "ewelink_token.json")
	c := NewClient(Options{APIURL: srv.URL, AppID: appID, AppSecret: secret, RedirectURL: "https://x/cb"}, path)
	h := OAuthHandler(c, slog.New(slog.NewTextHandler(io.Discard, nil)))

	// Wrong state: rejected, nothing stored.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/ewelink/oauth?code=c&state=bad", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("bad state: code %d", rec.Code)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("token stored despite bad state")
	}

	// Valid callback (empty region = default API URL).
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/ewelink/oauth?code=c&state="+c.OAuthState(), nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "подключён") {
		t.Fatalf("callback: %d %s", rec.Code, rec.Body.String())
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("token file: %v %v", fi, err)
	}

	// A fresh client reads the stored token and lists devices, skipping groups.
	c2 := NewClient(Options{APIURL: srv.URL, AppID: appID, AppSecret: secret}, path)
	ds, err := c2.Devices(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 1 || ds[0].Name != "Бойлер" || ds[0].FamilyID != "f1" || ds[0].Params["switch"] != "on" {
		t.Fatalf("devices = %+v", ds)
	}
}

func TestBadRegionRejected(t *testing.T) {
	c := NewClient(Options{AppID: appID, AppSecret: secret}, filepath.Join(t.TempDir(), "t.json"))
	rec := httptest.NewRecorder()
	OAuthHandler(c, slog.New(slog.NewTextHandler(io.Discard, nil))).ServeHTTP(rec,
		httptest.NewRequest("GET", "/ewelink/oauth?code=c&region=evil.com/x&state="+c.OAuthState(), nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("code %d", rec.Code)
	}
}
