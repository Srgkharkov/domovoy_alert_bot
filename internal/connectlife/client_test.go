package connectlife

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// fakeCloud serves the login chain and the gateway.
func fakeCloud(t *testing.T, logins *int) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		switch r.URL.Path {
		case "/login":
			*logins++
			if r.FormValue("password") != "pw" {
				reply(map[string]any{"errorCode": 403042, "errorMessage": "Invalid LoginID"})
				return
			}
			reply(map[string]any{"UID": "u1", "sessionInfo": map[string]any{"cookieValue": "cookie"}})
		case "/jwt":
			reply(map[string]any{"id_token": "idt"})
		case "/authorize":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["idToken"] != "idt" || body["thirdClientId"] != "u1" {
				t.Errorf("authorize body = %v", body)
			}
			reply(map[string]any{"code": "c1"})
		case "/token":
			reply(map[string]any{"access_token": "at", "expires_in": 3600, "refresh_token": "rt"})
		case "/clife-svc/pu/get_device_status_list":
			q := r.URL.Query()
			sig, err := base64.StdEncoding.DecodeString(q.Get("sign"))
			if q.Get("accessToken") != "at" || err != nil || len(sig) != 256 || len(q.Get("randStr")) != 32 {
				t.Errorf("bad gateway query: %v", q)
			}
			reply(map[string]any{"response": map[string]any{"resultCode": 0, "deviceList": []any{
				map[string]any{"deviceId": "d1", "puid": "p1", "deviceNickName": "AC", "deviceTypeCode": "009",
					"offlineState": 1, "statusList": map[string]any{"t_power": "1", "f_temp_in": 21}},
			}}})
		default:
			http.NotFound(w, r)
		}
	}))
}

func testClient(srv *httptest.Server, password string) *Client {
	c := NewClient("me@example.com", password)
	c.gateway = srv.URL
	c.urls = map[string]string{"login": srv.URL + "/login", "jwt": srv.URL + "/jwt",
		"authorize": srv.URL + "/authorize", "token": srv.URL + "/token"}
	return c
}

func TestLoginAndAppliances(t *testing.T) {
	logins := 0
	srv := fakeCloud(t, &logins)
	defer srv.Close()
	c := testClient(srv, "pw")
	for range 2 {
		list, err := c.Appliances(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		a := list[0]
		if !a.Online() || a.Status["t_power"] != "1" || a.Status["f_temp_in"] != "21" || a.PUID != "p1" {
			t.Fatalf("appliance = %+v", a)
		}
	}
	if logins != 1 {
		t.Errorf("logins = %d, want 1 (token cached)", logins)
	}
}

func TestBadPassword(t *testing.T) {
	logins := 0
	srv := fakeCloud(t, &logins)
	defer srv.Close()
	_, err := testClient(srv, "wrong").Appliances(t.Context())
	if e, ok := err.(*Error); !ok || e.Code != 403042 {
		t.Fatalf("err = %v", err)
	}
}

func TestSignGatewayDeterministicInput(t *testing.T) {
	// RSA PKCS#1 v1.5 is randomized; check shape only.
	s, err := signGateway(map[string]any{"b": "2", "a": map[string]any{"x": "1"}})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(raw) != 256 {
		t.Fatalf("sign = %q (%d bytes)", s, len(raw))
	}
}
