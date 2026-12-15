package esp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func dialESP(t *testing.T, srv *httptest.Server, token string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/esp/ws"
	hdr := http.Header{}
	if token != "" {
		hdr.Set("Authorization", "Bearer "+token)
	}
	return websocket.DefaultDialer.Dial(wsURL, hdr)
}

func waitUntil(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met before timeout")
}

func TestHubAuthAndLifecycle(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "esp_devices.json")
	hub, err := NewHub(Options{
		Tokens:       map[string]string{"dacha": "secret-tok"},
		StorePath:    storePath,
		PingInterval: 200 * time.Millisecond,
		PongWait:     time.Second,
		CmdTimeout:   2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()

	mux := http.NewServeMux()
	mux.Handle("/esp/ws", hub)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// Missing / wrong token -> 401.
	if _, resp, err := dialESP(t, srv, ""); err == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("empty token: err=%v resp=%v", err, resp)
	}
	if _, resp, err := dialESP(t, srv, "wrong"); err == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong token: err=%v resp=%v", err, resp)
	}

	// Valid connection + hello + state.
	ws, _, err := dialESP(t, srv, "secret-tok")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	room := 22.5
	hello := inMessage{
		Type:         "hello",
		DeviceID:     "ac-aabbccddeeff",
		Name:         "Кондиционер зал",
		Model:        "Bergen Apollo Q (hOn)",
		Firmware:     "0.1.0",
		Capabilities: []string{"climate", "sensors"},
		Climate:      &ClimateState{Power: true, Mode: "heat", Target: 24, Room: &room, Min: 16, Max: 30},
		Sensors: []SensorReading{
			{Key: "indoor_coil", Value: 41.5},
			{Key: "outdoor_temp", Value: 3},
		},
	}
	if err := ws.WriteJSON(hello); err != nil {
		t.Fatal(err)
	}

	waitUntil(t, func() bool {
		devs := hub.Devices("dacha")
		return len(devs) == 1 && devs[0].Online && devs[0].Climate != nil
	})
	devs := hub.Devices("dacha")
	if devs[0].Name != "Кондиционер зал" || devs[0].Climate.Target != 24 || len(devs[0].Sensors) != 2 {
		t.Fatalf("unexpected device: %+v", devs[0])
	}

	// Send climate command and respond with ack from fake ESP.
	done := make(chan error, 1)
	go func() {
		var cmd outCommand
		if err := ws.ReadJSON(&cmd); err != nil {
			done <- err
			return
		}
		if cmd.Type != "cmd" || cmd.Action != "set_climate" || cmd.Mode != "cool" || *cmd.Target != 21 || !*cmd.Power {
			done <- errors.New("unexpected command payload")
			return
		}
		ack := inMessage{
			Type:    "ack",
			ReqID:   cmd.ReqID,
			OK:      true,
			Climate: &ClimateState{Power: true, Mode: "cool", Target: 21, Room: &room, Min: 16, Max: 30},
		}
		done <- ws.WriteJSON(ack)
	}()

	on, target := true, 21.0
	if err := hub.SetClimate(context.Background(), "dacha", "ac-aabbccddeeff", ClimateCommand{
		Power: &on, Mode: "cool", Target: &target,
	}); err != nil {
		t.Fatalf("SetClimate: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("fake esp: %v", err)
	}
	if got := hub.Devices("dacha")[0].Climate; got.Mode != "cool" || got.Target != 21 {
		t.Fatalf("state not updated from ack: %+v", got)
	}

	// Disconnect -> marked offline, SetClimate returns ErrOffline.
	_ = ws.Close()
	waitUntil(t, func() bool {
		devs := hub.Devices("dacha")
		return len(devs) == 1 && !devs[0].Online
	})
	if err := hub.SetClimate(context.Background(), "dacha", "ac-aabbccddeeff", ClimateCommand{Power: &on}); !errors.Is(err, ErrOffline) {
		t.Fatalf("offline SetClimate = %v, want ErrOffline", err)
	}

	// Reload hub from disk -> offline device is still present.
	hub2, err := NewHub(Options{Tokens: map[string]string{"dacha": "secret-tok"}, StorePath: storePath})
	if err != nil {
		t.Fatal(err)
	}
	devs2 := hub2.Devices("dacha")
	if len(devs2) != 1 || devs2[0].Online || devs2[0].Name != "Кондиционер зал" || devs2[0].Climate.Target != 21 {
		t.Fatalf("reloaded devices = %+v", devs2)
	}
}

func TestHubReconnectReplacesStaleConnection(t *testing.T) {
	hub, err := NewHub(Options{Tokens: map[string]string{"h1": "tok"}})
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	srv := httptest.NewServer(hub)
	defer srv.Close()

	ws1, _, err := dialESP(t, srv, "tok")
	if err != nil {
		t.Fatal(err)
	}
	_ = ws1.WriteJSON(inMessage{Type: "hello", DeviceID: "dev1", Name: "AC 1"})
	waitUntil(t, func() bool {
		ds := hub.Devices("h1")
		return len(ds) == 1 && ds[0].Online
	})

	// Second connection with same device_id replaces ws1 without marking offline.
	ws2, _, err := dialESP(t, srv, "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer ws2.Close()
	_ = ws2.WriteJSON(inMessage{Type: "hello", DeviceID: "dev1", Name: "AC 1 renamed"})
	waitUntil(t, func() bool {
		ds := hub.Devices("h1")
		return len(ds) == 1 && ds[0].Online && ds[0].Name == "AC 1 renamed"
	})

	// Closing ws1 must not mark ws2 offline.
	_ = ws1.Close()
	time.Sleep(50 * time.Millisecond)
	if ds := hub.Devices("h1"); len(ds) != 1 || !ds[0].Online {
		t.Fatalf("ws2 marked offline after ws1 closed: %+v", ds)
	}
}

func TestHubCommandTimeoutAndRejection(t *testing.T) {
	hub, err := NewHub(Options{
		Tokens:     map[string]string{"h1": "tok"},
		CmdTimeout: 120 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	srv := httptest.NewServer(hub)
	defer srv.Close()

	ws, _, err := dialESP(t, srv, "tok")
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	_ = ws.WriteJSON(inMessage{Type: "hello", DeviceID: "dev1", Name: "AC"})
	waitUntil(t, func() bool {
		ds := hub.Devices("h1")
		return len(ds) == 1 && ds[0].Online
	})

	// No ack -> ErrNotConfirmed.
	on := true
	err = hub.SetClimate(context.Background(), "h1", "dev1", ClimateCommand{Power: &on})
	if !errors.Is(err, ErrNotConfirmed) {
		t.Fatalf("timeout err = %v, want ErrNotConfirmed", err)
	}
	// Drain first command from client buffer.
	var first outCommand
	_ = ws.ReadJSON(&first)

	// Non-retryable rejection -> error that is NOT ErrNotConfirmed.
	go func() {
		var cmd outCommand
		if err := ws.ReadJSON(&cmd); err != nil {
			return
		}
		no := false
		raw, _ := json.Marshal(inMessage{Type: "ack", ReqID: cmd.ReqID, OK: false, Retryable: &no, Error: "bad mode"})
		_ = ws.WriteMessage(websocket.TextMessage, raw)
	}()
	err = hub.SetClimate(context.Background(), "h1", "dev1", ClimateCommand{Mode: "bogus"})
	if err == nil || errors.Is(err, ErrNotConfirmed) || errors.Is(err, ErrOffline) {
		t.Fatalf("non-retryable err = %v", err)
	}
}
