package home

import (
	"context"
	"testing"

	"github.com/srgkharkov/domovoy_alert_bot/internal/tuya"
)

type fakeTuyaAPI struct {
	specCalls int
	sent      map[string][]tuya.Status
}

func (f *fakeTuyaAPI) SendCommands(_ context.Context, id string, cmds []tuya.Status) error {
	if f.sent == nil {
		f.sent = map[string][]tuya.Status{}
	}
	f.sent[id] = append(f.sent[id], cmds...)
	return nil
}

func (f *fakeTuyaAPI) HomeDevices(context.Context, int64) ([]tuya.Device, error) {
	return []tuya.Device{
		{ID: "m", Name: "Счётчик", Online: true, Status: []tuya.Status{
			{Code: "forward_energy_total", Value: float64(317428)},
			{Code: "power_total", Value: float64(1250)}, // kW, scale 3
			{Code: "fault", Value: float64(0)},
		}},
		{ID: "g", Name: "Шлюз", Online: true}, // no readings, no spec request
		{ID: "l", Name: "Свет снаружи", Online: true, Status: []tuya.Status{
			{Code: "switch_1", Value: false}, {Code: "countdown_1", Value: float64(0)}, {Code: "relay_status", Value: "power_off"},
		}},
		{ID: "r", Name: "Реле", Online: true, Status: []tuya.Status{{Code: "switch_2", Value: true}, {Code: "switch_1", Value: false}}},
		{ID: "x", Name: "Офлайн", Online: false, Status: []tuya.Status{{Code: "switch", Value: true}}},
		{ID: "k", Name: "Кухня", Online: false, Status: []tuya.Status{
			{Code: "va_temperature", Value: float64(121)},
			{Code: "temp_unit_convert", Value: "c"},
		}},
	}, nil
}

func (f *fakeTuyaAPI) Specification(_ context.Context, id string) ([]tuya.StatusSpec, error) {
	f.specCalls++
	switch id {
	case "m":
		return []tuya.StatusSpec{
			{Code: "forward_energy_total", Unit: "kW·h", Scale: 2},
			{Code: "power_total", Unit: "kW", Scale: 3},
		}, nil
	case "k":
		return []tuya.StatusSpec{{Code: "va_temperature", Unit: "℃", Scale: 1}}, nil
	}
	return nil, nil
}

func TestTuyaReadings(t *testing.T) {
	api := &fakeTuyaAPI{}
	h := NewTuya(api, 1, "Викендица")
	if h.ID() != "tuya-1" {
		t.Fatalf("ID = %q", h.ID())
	}

	for range 2 {
		rs, err := h.Readings(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		want := []Reading{
			{DeviceID: "k", Device: "Кухня", Online: false, Kind: Temperature, Value: 12.1},
			{DeviceID: "m", Device: "Счётчик", Online: true, Kind: Power, Value: 1250},
			{DeviceID: "m", Device: "Счётчик", Online: true, Kind: Energy, Value: 3174.28},
		}
		if len(rs) != len(want) {
			t.Fatalf("readings = %+v", rs)
		}
		for i := range want {
			d := rs[i].Value - want[i].Value
			if rs[i].DeviceID != want[i].DeviceID || rs[i].Kind != want[i].Kind || rs[i].Online != want[i].Online || d > 1e-9 || d < -1e-9 {
				t.Errorf("reading %d = %+v, want %+v", i, rs[i], want[i])
			}
		}
	}
	if api.specCalls != 2 {
		t.Errorf("spec calls = %d, want 2 (cached, gateway skipped)", api.specCalls)
	}
}

func TestTuyaSwitches(t *testing.T) {
	api := &fakeTuyaAPI{}
	h := NewTuya(api, 1, "Викендица")
	list, err := h.Switches(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []Switch{
		{ID: "l/switch_1", Label: "Свет снаружи"},
		{ID: "r/switch_1", Label: "Реле · 1"},
		{ID: "r/switch_2", Label: "Реле · 2", On: true},
	}
	if len(list) != len(want) {
		t.Fatalf("switches = %+v", list)
	}
	for i := range want {
		if list[i] != want[i] {
			t.Errorf("switch %d = %+v, want %+v", i, list[i], want[i])
		}
	}
	if err := h.SetSwitch(context.Background(), "l/switch_1", true); err != nil {
		t.Fatal(err)
	}
	if got := api.sent["l"]; len(got) != 1 || got[0].Code != "switch_1" || got[0].Value != true {
		t.Errorf("sent = %+v", api.sent)
	}
	if h.SetSwitch(context.Background(), "bad", true) == nil {
		t.Error("bad id must fail")
	}
}
