package home

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/srgkharkov/domovoy_alert_bot/internal/tuya"
)

// TuyaAPI is the subset of the Tuya client used here.
type TuyaAPI interface {
	HomeDevices(ctx context.Context, homeID int64) ([]tuya.Device, error)
	Specification(ctx context.Context, deviceID string) ([]tuya.StatusSpec, error)
	SendCommands(ctx context.Context, deviceID string, cmds []tuya.Status) error
}

// tuyaReadingCodes maps Tuya data point codes to reading kinds.
// Different product lines use different codes for the same quantity.
var tuyaReadingCodes = map[string]Kind{
	"va_temperature":       Temperature,
	"temp_current":         Temperature,
	"va_humidity":          Humidity,
	"humidity_value":       Humidity,
	"battery_percentage":   Battery,
	"power_total":          Power, // energy meters, usually kW
	"cur_power":            Power, // smart plugs, usually W
	"forward_energy_total": Energy,
	"add_ele":              Energy,
}

// tuyaCategoryNames gives readable model names for common categories:
// product names are often Chinese ("温湿度").
var tuyaCategoryNames = map[string]string{
	"wsdcg": "датчик температуры и влажности",
	"zndb":  "счётчик электроэнергии",
	"wg2":   "шлюз",
	"cz":    "розетка",
	"pc":    "удлинитель",
	"kg":    "выключатель",
	"tdq":   "реле",
	"dj":    "лампа",
	"sj":    "датчик протечки",
	"wk":    "термостат",
}

// Tuya adapts one Tuya app home to the Home interface.
type Tuya struct {
	api    TuyaAPI
	homeID int64
	name   string

	mu    sync.Mutex
	specs map[string]map[string]tuya.StatusSpec // deviceID -> code -> spec
}

func NewTuya(api TuyaAPI, homeID int64, name string) *Tuya {
	return &Tuya{api: api, homeID: homeID, name: name, specs: map[string]map[string]tuya.StatusSpec{}}
}

// TuyaID builds the home ID for a Tuya home.
func TuyaID(homeID int64) string { return fmt.Sprintf("tuya-%d", homeID) }

func (t *Tuya) ID() string    { return TuyaID(t.homeID) }
func (t *Tuya) Name() string  { return t.name }
func (t *Tuya) HomeID() int64 { return t.homeID }

func (t *Tuya) Devices(ctx context.Context) ([]Device, error) {
	list, err := t.api.HomeDevices(ctx, t.homeID)
	if err != nil {
		return nil, err
	}
	out := make([]Device, 0, len(list))
	for _, d := range list {
		model := d.ProductName
		if name, ok := tuyaCategoryNames[d.Category]; ok {
			model = name
		} else if model == "" {
			model = d.Model
		}
		out = append(out, Device{Name: d.Name, Model: model, Online: d.Online})
	}
	return out, nil
}

// Readings returns sensor values of all devices, sorted by device name.
// Offline devices report their last known values with Online=false.
func (t *Tuya) Readings(ctx context.Context) ([]Reading, error) {
	list, err := t.api.HomeDevices(ctx, t.homeID)
	if err != nil {
		return nil, err
	}
	var out []Reading
	for _, d := range list {
		specs, err := t.spec(ctx, d)
		if err != nil {
			return nil, err
		}
		for _, s := range d.Status {
			kind, ok := tuyaReadingCodes[s.Code]
			if !ok {
				continue
			}
			spec := specs[s.Code]
			v, ok := tuya.Scaled(s.Value, spec.Scale)
			if !ok {
				continue
			}
			if kind == Power && strings.EqualFold(spec.Unit, "kW") {
				v *= 1000
			}
			out = append(out, Reading{DeviceID: d.ID, Device: d.Name, Online: d.Online, Kind: kind, Value: v})
		}
	}
	sortReadings(out)
	return out, nil
}

// spec returns cached data point specs; they never change for a device.
func (t *Tuya) spec(ctx context.Context, d tuya.Device) (map[string]tuya.StatusSpec, error) {
	t.mu.Lock()
	cached, ok := t.specs[d.ID]
	t.mu.Unlock()
	if ok {
		return cached, nil
	}
	// Only devices with known reading codes need a spec request.
	need := false
	for _, s := range d.Status {
		if _, ok := tuyaReadingCodes[s.Code]; ok {
			need = true
			break
		}
	}
	m := map[string]tuya.StatusSpec{}
	if need {
		list, err := t.api.Specification(ctx, d.ID)
		if err != nil {
			return nil, err
		}
		for _, s := range list {
			m[s.Code] = s
		}
	}
	t.mu.Lock()
	t.specs[d.ID] = m
	t.mu.Unlock()
	return m, nil
}

// switchCodes returns the on/off data points of a device: "switch",
// "switch_led" (lights) and "switch_1".."switch_N" (relays, breakers).
func switchCodes(d tuya.Device) []string {
	var out []string
	for _, s := range d.Status {
		if _, isBool := s.Value.(bool); !isBool {
			continue
		}
		c := s.Code
		if c == "switch" || c == "switch_led" || strings.HasPrefix(c, "switch_") && isDigits(c[len("switch_"):]) {
			out = append(out, c)
		}
	}
	sort.Strings(out)
	return out
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// Switches returns on/off channels of online devices. IDs: "<deviceid>/<code>".
// Devices with several channels are labelled "<name> · <n>".
func (t *Tuya) Switches(ctx context.Context) ([]Switch, error) {
	list, err := t.api.HomeDevices(ctx, t.homeID)
	if err != nil {
		return nil, err
	}
	var out []Switch
	for _, d := range list {
		if !d.Online {
			continue
		}
		codes := switchCodes(d)
		for _, c := range codes {
			label := d.Name
			if len(codes) > 1 {
				label = fmt.Sprintf("%s · %s", d.Name, strings.TrimPrefix(c, "switch_"))
			}
			var on bool
			for _, s := range d.Status {
				if s.Code == c {
					on, _ = s.Value.(bool)
				}
			}
			out = append(out, Switch{ID: d.ID + "/" + c, Label: label, On: on})
		}
	}
	return out, nil
}

// SetSwitch turns a channel on or off.
func (t *Tuya) SetSwitch(ctx context.Context, id string, on bool) error {
	deviceID, code, ok := strings.Cut(id, "/")
	if !ok || deviceID == "" || code == "" {
		return fmt.Errorf("bad tuya switch id %q", id)
	}
	return t.api.SendCommands(ctx, deviceID, []tuya.Status{{Code: code, Value: on}})
}
