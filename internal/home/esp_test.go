package home

import (
	"context"
	"errors"
	"testing"

	"github.com/srgkharkov/domovoy_alert_bot/internal/esp"
)

type fakeESPHub struct {
	devices []esp.Device
	lastCmd esp.ClimateCommand
	lastID  string
	err     error
}

func (f *fakeESPHub) Devices(string) []esp.Device { return f.devices }
func (f *fakeESPHub) SetClimate(_ context.Context, _, id string, cmd esp.ClimateCommand) error {
	f.lastID, f.lastCmd = id, cmd
	return f.err
}

func TestESPHomeAdapter(t *testing.T) {
	room := 22.5
	hub := &fakeESPHub{
		devices: []esp.Device{
			{
				HomeID:       "apt",
				ID:           "ac-aabbcc",
				Name:         "Кондиционер зал",
				Model:        "Bergen Apollo Q (hOn)",
				Capabilities: []string{"climate", "sensors"},
				Online:       true,
				Climate:      &esp.ClimateState{Power: true, Mode: ModeHeat, Target: 24, Room: &room, Min: 16, Max: 30},
				Sensors: []esp.SensorReading{
					{Key: "indoor_coil", Value: 41.5},
					{Key: "compressor_hz", Value: 45},
				},
			},
			{
				HomeID:       "apt",
				ID:           "ac-112233",
				Name:         "Спальня",
				Capabilities: []string{"climate"},
				Online:       false,
				Climate:      &esp.ClimateState{Power: false, Mode: ModeCool, Target: 21, Min: 16, Max: 30},
			},
		},
	}

	h := NewESP(hub, "apt", "Квартира")
	ctx := context.Background()

	devs, err := h.Devices(ctx)
	if err != nil || len(devs) != 2 || devs[0].Model != "Bergen Apollo Q (hOn)" || devs[1].Model != "ESP32" {
		t.Fatalf("Devices = %+v, err=%v", devs, err)
	}

	readings, err := h.Readings(ctx)
	if err != nil || len(readings) != 3 {
		t.Fatalf("Readings = %+v, err=%v", readings, err)
	}
	if readings[0].Kind != Temperature || readings[0].Value != 22.5 || readings[0].DeviceID != "ac-aabbcc" {
		t.Errorf("room reading = %+v", readings[0])
	}
	if readings[1].Kind != Diagnostic || readings[1].Label != "теплообм. внутр." || readings[1].Unit != "°C" {
		t.Errorf("coil reading = %+v", readings[1])
	}
	if readings[2].Kind != Diagnostic || readings[2].Label != "компрессор" || readings[2].Unit != "Гц" {
		t.Errorf("compressor reading = %+v", readings[2])
	}

	sws, err := h.Switches(ctx)
	if err != nil || len(sws) != 2 || !sws[0].Settings || sws[0].Label != "🔥 Кондиционер зал" || sws[1].Label != "❄️ Спальня (нет связи)" {
		t.Fatalf("Switches = %+v, err=%v", sws, err)
	}

	cls, err := h.Climates(ctx)
	if err != nil || len(cls) != 2 || cls[0].Min != 16 || cls[0].Max != 30 || !cls[0].HasRoom || cls[0].Room != 22.5 {
		t.Fatalf("Climates = %+v, err=%v", cls, err)
	}

	on, target := true, 25.0
	if err := h.SetClimate(ctx, "ac-aabbcc", ClimateChange{Power: &on, Mode: ModeCool, Target: &target}); err != nil {
		t.Fatalf("SetClimate: %v", err)
	}
	if hub.lastID != "ac-aabbcc" || hub.lastCmd.Mode != ModeCool || *hub.lastCmd.Target != 25 {
		t.Fatalf("unexpected cmd: id=%q cmd=%+v", hub.lastID, hub.lastCmd)
	}

	hub.err = esp.ErrOffline
	if err := h.SetSwitch(ctx, "ac-112233", true); !Unreachable(err) || !errors.Is(err, ErrOffline) {
		t.Fatalf("offline error = %v, want Unreachable/ErrOffline", err)
	}
	hub.err = esp.ErrNotConfirmed
	if err := h.SetSwitch(ctx, "ac-112233", true); !Unreachable(err) || !errors.Is(err, ErrNotConfirmed) {
		t.Fatalf("unconfirmed error = %v, want Unreachable/ErrNotConfirmed", err)
	}
}
