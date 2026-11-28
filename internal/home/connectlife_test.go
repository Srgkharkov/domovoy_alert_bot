package home

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/srgkharkov/domovoy_alert_bot/internal/connectlife"
)

// fakeCL simulates a flaky cloud: reads come from a script, commands are
// applied only from the n-th call.
type fakeCL struct {
	reads    [][]connectlife.Appliance
	readN    int
	power    string
	applyOn  int // SetProperties call number that takes effect (0 = never)
	setCalls int
	offline  bool // SetProperties fails with "Device offline"
}

func ac(online bool, power string) connectlife.Appliance {
	st := 0
	if online {
		st = 1
	}
	return connectlife.Appliance{DeviceID: "d", PUID: "p1", Name: "Кондиционер", TypeCode: acType, OfflineState: st,
		Status: map[string]string{"t_power": power, "f_temp_in": "21", "t_work_mode": "1"}}
}

func (f *fakeCL) Appliances(context.Context) ([]connectlife.Appliance, error) {
	if f.reads != nil {
		i := min(f.readN, len(f.reads)-1)
		f.readN++
		return f.reads[i], nil
	}
	return []connectlife.Appliance{ac(true, f.power)}, nil
}

func (f *fakeCL) SetProperties(_ context.Context, _ string, p map[string]string) error {
	f.setCalls++
	if f.offline {
		return &connectlife.Error{Endpoint: "/device/pu/property/set", Code: 5, Msg: "Device offline"}
	}
	if f.applyOn != 0 && f.setCalls >= f.applyOn {
		f.power = p["t_power"]
	}
	return nil
}

func newTestCL(api ConnectLifeAPI) (*ConnectLife, *[]time.Duration) {
	c := NewConnectLife(api, "connectlife", "x")
	var slept []time.Duration
	c.sleep = func(_ context.Context, d time.Duration) error { slept = append(slept, d); return nil }
	return c, &slept
}

func TestConnectLifeReadRetriesWhileOffline(t *testing.T) {
	api := &fakeCL{reads: [][]connectlife.Appliance{{ac(false, "0")}, {ac(true, "1")}}}
	c, slept := newTestCL(api)
	sw, err := c.Switches(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(sw) != 1 || !sw[0].On || sw[0].Label != "🔥 Кондиционер" || len(*slept) != 1 {
		t.Fatalf("switches = %+v, slept %v", sw, *slept)
	}

	// Still offline after all attempts: shown, marked.
	c2, _ := newTestCL(&fakeCL{reads: [][]connectlife.Appliance{{ac(false, "0")}}})
	sw, _ = c2.Switches(context.Background())
	if len(sw) != 1 || sw[0].Label != "🔥 Кондиционер (нет связи)" {
		t.Fatalf("offline switch = %+v", sw)
	}
}

func TestConnectLifeCommandVerified(t *testing.T) {
	for _, tt := range []struct {
		name    string
		api     *fakeCL
		wantErr error
	}{
		{"applied", &fakeCL{power: "0", applyOn: 1}, nil},
		{"not applied", &fakeCL{power: "0"}, ErrNotConfirmed},
		{"offline", &fakeCL{power: "0", offline: true}, ErrOffline},
	} {
		c, slept := newTestCL(tt.api)
		err := c.SetSwitch(context.Background(), "p1", true)
		if tt.wantErr == nil && err != nil || tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
			t.Errorf("%s: err = %v", tt.name, err)
		}
		if tt.api.setCalls != 1 {
			t.Errorf("%s: set calls = %d, want 1 (retries are the caller's job)", tt.name, tt.api.setCalls)
		}
		// No verification wait when the cloud already said "offline".
		wantSleep := 1
		if tt.wantErr == ErrOffline {
			wantSleep = 0
		}
		if len(*slept) != wantSleep {
			t.Errorf("%s: slept %v", tt.name, *slept)
		}
		if Unreachable(err) != (tt.wantErr != nil) {
			t.Errorf("%s: Unreachable = %v", tt.name, Unreachable(err))
		}
	}
}

func TestCompositeToleratesFailingPart(t *testing.T) {
	bad := NewConnectLife(errCL{}, "connectlife", "ConnectLife")
	bad.sleep = func(context.Context, time.Duration) error { return nil }
	c := NewComposite(NewEWeLink(&fakeEWeLink{}, "ewelink", "Викендица", ""), bad)

	devs, err := c.Devices(context.Background())
	if err != nil || devs[len(devs)-1].Name != "⚠️ ConnectLife" {
		t.Fatalf("devices = %+v, %v", devs, err)
	}
	sw, err := c.Switches(context.Background())
	if err != nil || len(sw) != 4 {
		t.Fatalf("switches = %+v, %v", sw, err)
	}
	if _, err := NewComposite(bad).Switches(context.Background()); err == nil {
		t.Error("all parts failing must return an error")
	}
}

type errCL struct{}

func (errCL) Appliances(context.Context) ([]connectlife.Appliance, error) {
	return nil, errors.New("timeout")
}
func (errCL) SetProperties(context.Context, string, map[string]string) error { return nil }

func TestConnectLifeClimate(t *testing.T) {
	api := &fakeCL{power: "1", applyOn: 1}
	c, _ := newTestCL(api)
	list, err := c.Climates(context.Background())
	if err != nil || len(list) != 1 {
		t.Fatalf("climates = %+v, %v", list, err)
	}
	if cl := list[0]; !cl.On || cl.Room != 21 || !cl.HasRoom || cl.Max != 30 {
		t.Errorf("climate = %+v", cl)
	}

	target := 24.0
	off := false
	rec := &recCL{fakeCL: api}
	c2, _ := newTestCL(rec)
	_ = c2.SetClimate(context.Background(), "p1", ClimateChange{Power: &off, Mode: ModeCool, Target: &target})
	want := map[string]string{"t_power": "0", "t_work_mode": "2", "t_temp": "24"}
	for k, v := range want {
		if rec.last[k] != v {
			t.Errorf("%s = %q, want %q (sent %v)", k, rec.last[k], v, rec.last)
		}
	}
	if err := c2.SetClimate(context.Background(), "p1", ClimateChange{Mode: "hot"}); err == nil {
		t.Error("unknown mode must fail")
	}

	comp := NewComposite(NewEWeLink(&fakeEWeLink{}, "ewelink", "x", ""), c2)
	cls, err := comp.Climates(context.Background())
	if err != nil || len(cls) != 1 || cls[0].ID != "1:p1" {
		t.Fatalf("composite climates = %+v, %v", cls, err)
	}
	if err := comp.SetClimate(context.Background(), "0:p1", ClimateChange{Mode: ModeCool}); err == nil {
		t.Error("part without climates must fail")
	}
}

// recCL records the properties of the last command.
type recCL struct {
	*fakeCL
	last map[string]string
}

func (r *recCL) SetProperties(ctx context.Context, puid string, p map[string]string) error {
	r.last = p
	return nil
}
