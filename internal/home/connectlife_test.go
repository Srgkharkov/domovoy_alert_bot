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
}

func ac(online bool, power string) connectlife.Appliance {
	st := 0
	if online {
		st = 1
	}
	return connectlife.Appliance{DeviceID: "d", PUID: "p1", Name: "Кондиционер", TypeCode: acType, OfflineState: st,
		Status: map[string]string{"t_power": power, "f_temp_in": "21"}}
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
	if len(sw) != 1 || !sw[0].On || sw[0].Label != "❄️ Кондиционер" || len(*slept) != 1 {
		t.Fatalf("switches = %+v, slept %v", sw, *slept)
	}

	// Still offline after all attempts: shown, marked.
	c2, _ := newTestCL(&fakeCL{reads: [][]connectlife.Appliance{{ac(false, "0")}}})
	sw, _ = c2.Switches(context.Background())
	if len(sw) != 1 || sw[0].Label != "❄️ Кондиционер (нет связи)" {
		t.Fatalf("offline switch = %+v", sw)
	}
}

func TestConnectLifeCommandVerified(t *testing.T) {
	for _, tt := range []struct {
		name     string
		applyOn  int
		wantErr  error
		wantSets int
	}{
		{"first try", 1, nil, 1},
		{"re-sent", 2, nil, 2},
		{"never", 0, ErrNotConfirmed, 2},
	} {
		api := &fakeCL{power: "0", applyOn: tt.applyOn}
		c, slept := newTestCL(api)
		err := c.SetSwitch(context.Background(), "p1", true)
		if !errors.Is(err, tt.wantErr) || (tt.wantErr == nil && err != nil) {
			t.Errorf("%s: err = %v", tt.name, err)
		}
		if api.setCalls != tt.wantSets || len(*slept) != tt.wantSets || (*slept)[0] != 15*time.Second {
			t.Errorf("%s: sets %d, slept %v", tt.name, api.setCalls, *slept)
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
