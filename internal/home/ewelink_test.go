package home

import (
	"context"
	"reflect"
	"testing"

	"github.com/srgkharkov/domovoy_alert_bot/internal/ewelink"
)

type fakeEWeLink struct {
	family string
	set    []map[string]any
}

func (f *fakeEWeLink) Devices(_ context.Context, familyID string) ([]ewelink.Device, error) {
	f.family = familyID
	return []ewelink.Device{
		{ID: "boiler", Name: "Бойлер", Online: true, Brand: "Sonoff", Model: "TH16",
			Params: map[string]any{"switch": "off", "currentTemperature": "unavailable", "currentHumidity": "41.5"}},
		{ID: "valve", Name: "Полив", Online: true, Params: map[string]any{"switch": false, "battery": float64(40)}},
		{ID: "duo", Name: "Свет", Online: true, Params: map[string]any{"switches": []any{
			map[string]any{"switch": "on", "outlet": float64(0)},
			map[string]any{"switch": "off", "outlet": float64(1)},
		}}},
		{ID: "car", Name: "Свет у машины", Online: false, Params: map[string]any{"switch": "off"}},
	}, nil
}

func (f *fakeEWeLink) SetParams(_ context.Context, id string, p map[string]any) error {
	p["_id"] = id
	f.set = append(f.set, p)
	return nil
}

func TestEWeLinkSwitches(t *testing.T) {
	api := &fakeEWeLink{}
	e := NewEWeLink(api, "ewelink", "Викендица", "fam1")
	got, err := e.Switches(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []Switch{
		{ID: "boiler", Label: "Бойлер", On: false},
		{ID: "valve", Label: "Полив", On: false},
		{ID: "duo/0", Label: "Свет · 1", On: true},
		{ID: "duo/1", Label: "Свет · 2", On: false},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("switches = %+v", got)
	}
	if api.family != "fam1" {
		t.Errorf("family filter = %q", api.family)
	}

	_ = e.SetSwitch(context.Background(), "boiler", true)
	_ = e.SetSwitch(context.Background(), "valve", true)
	_ = e.SetSwitch(context.Background(), "duo/1", true)
	if api.set[0]["switch"] != "on" {
		t.Errorf("boiler: %v", api.set[0])
	}
	if api.set[1]["switch"] != true {
		t.Errorf("valve must get a boolean: %v", api.set[1])
	}
	ch := api.set[2]["switches"].([]map[string]any)[0]
	if ch["switch"] != "on" || ch["outlet"] != 1 {
		t.Errorf("duo: %v", api.set[2])
	}
	if err := e.SetSwitch(context.Background(), "nope", true); err == nil {
		t.Error("unknown device must fail")
	}
}

func TestEWeLinkReadingsSkipUnavailable(t *testing.T) {
	rs, err := NewEWeLink(&fakeEWeLink{}, "ewelink", "x", "").Readings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 2 || rs[0].Kind != Humidity || rs[0].Value != 41.5 || rs[1].Kind != Battery {
		t.Fatalf("readings = %+v", rs)
	}
}

func TestCompositeRoutesSwitches(t *testing.T) {
	api := &fakeEWeLink{}
	c := NewComposite(NewTuya(&fakeTuyaAPI{}, 7, "Викендица"), NewEWeLink(api, "ewelink", "-", ""))
	if c.ID() != "tuya-7" || c.Name() != "Викендица" {
		t.Fatalf("id/name = %s/%s", c.ID(), c.Name())
	}
	sw, err := c.Switches(context.Background())
	if err != nil || len(sw) != 7 || sw[0].ID != "1:boiler" { // 4 eWeLink + 3 Tuya
		t.Fatalf("switches = %+v, %v", sw, err)
	}
	if err := c.SetSwitch(context.Background(), "1:valve", true); err != nil || api.set[0]["_id"] != "valve" {
		t.Fatalf("set: %v %v", err, api.set)
	}
	if err := c.SetSwitch(context.Background(), "0:l/switch_1", true); err != nil {
		t.Fatalf("set tuya: %v", err)
	}
	for _, bad := range []string{"0:x", "9:x", "x"} {
		if c.SetSwitch(context.Background(), bad, true) == nil {
			t.Errorf("SetSwitch(%q) must fail", bad)
		}
	}
	rs, err := c.Readings(context.Background())
	if err != nil || len(rs) != 5 { // 3 Tuya + 2 eWeLink
		t.Fatalf("readings = %+v, %v", rs, err)
	}
	devs, _ := c.Devices(context.Background())
	if len(devs) != 10 {
		t.Errorf("devices = %d", len(devs))
	}
}
