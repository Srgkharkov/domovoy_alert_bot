package home

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/srgkharkov/domovoy_alert_bot/internal/ewelink"
)

// EWeLinkAPI is the subset of the eWeLink client used here.
type EWeLinkAPI interface {
	Devices(ctx context.Context, familyID string) ([]ewelink.Device, error)
	SetParams(ctx context.Context, deviceID string, params map[string]any) error
}

// eWeLink param names mapped to reading kinds. Values may be numbers or
// strings ("21.5", "unavailable" when no sensor is attached).
var ewelinkReadingParams = map[string]Kind{
	"currentTemperature": Temperature,
	"temperature":        Temperature,
	"currentHumidity":    Humidity,
	"humidity":           Humidity,
	"battery":            Battery,
	"power":              Power,
}

// EWeLink adapts the devices of one eWeLink family (home) to the Home interface.
type EWeLink struct {
	api      EWeLinkAPI
	id, name string
	familyID string // "" = all families
}

func NewEWeLink(api EWeLinkAPI, id, name, familyID string) *EWeLink {
	return &EWeLink{api: api, id: id, name: name, familyID: familyID}
}

func (e *EWeLink) ID() string   { return e.id }
func (e *EWeLink) Name() string { return e.name }

func (e *EWeLink) Devices(ctx context.Context) ([]Device, error) {
	list, err := e.api.Devices(ctx, e.familyID)
	if err != nil {
		return nil, err
	}
	out := make([]Device, 0, len(list))
	for _, d := range list {
		out = append(out, Device{Name: d.Name, Model: strings.TrimSpace(d.Brand + " " + d.Model), Online: d.Online})
	}
	return out, nil
}

func (e *EWeLink) Readings(ctx context.Context) ([]Reading, error) {
	list, err := e.api.Devices(ctx, e.familyID)
	if err != nil {
		return nil, err
	}
	var out []Reading
	for _, d := range list {
		for param, kind := range ewelinkReadingParams {
			if v, ok := number(d.Params[param]); ok {
				out = append(out, Reading{DeviceID: d.ID, Device: d.Name, Online: d.Online, Kind: kind, Value: v})
			}
		}
	}
	sortReadings(out)
	return out, nil
}

// Switches returns single-channel ("switch") and multi-channel ("switches")
// devices that are online. Switch IDs: "<deviceid>" or "<deviceid>/<outlet>".
func (e *EWeLink) Switches(ctx context.Context) ([]Switch, error) {
	list, err := e.api.Devices(ctx, e.familyID)
	if err != nil {
		return nil, err
	}
	var out []Switch
	for _, d := range list {
		if !d.Online {
			continue
		}
		if v, ok := d.Params["switch"]; ok {
			if on, ok := switchState(v); ok {
				out = append(out, Switch{ID: d.ID, Label: d.Name, On: on})
			}
			continue
		}
		chans, _ := d.Params["switches"].([]any)
		for _, c := range chans {
			m, _ := c.(map[string]any)
			outlet, okOut := number(m["outlet"])
			on, okOn := switchState(m["switch"])
			if !okOut || !okOn {
				continue
			}
			out = append(out, Switch{
				ID:    fmt.Sprintf("%s/%d", d.ID, int(outlet)),
				Label: fmt.Sprintf("%s · %d", d.Name, int(outlet)+1),
				On:    on,
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out, nil
}

// SetSwitch turns a channel on or off. The value type follows the device:
// most use "on"/"off", some (e.g. the SWV valve) a boolean.
func (e *EWeLink) SetSwitch(ctx context.Context, id string, on bool) error {
	deviceID, outlet, multi := strings.Cut(id, "/")
	list, err := e.api.Devices(ctx, e.familyID)
	if err != nil {
		return err
	}
	for _, d := range list {
		if d.ID != deviceID {
			continue
		}
		if !multi {
			return e.api.SetParams(ctx, deviceID, map[string]any{"switch": switchValue(d.Params["switch"], on)})
		}
		n, err := strconv.Atoi(outlet)
		if err != nil {
			return fmt.Errorf("bad outlet %q", outlet)
		}
		return e.api.SetParams(ctx, deviceID, map[string]any{
			"switches": []map[string]any{{"switch": switchValue("on", on), "outlet": n}},
		})
	}
	return fmt.Errorf("ewelink device %s not found", deviceID)
}

// switchState reads "on"/"off" or a boolean.
func switchState(v any) (bool, bool) {
	switch s := v.(type) {
	case bool:
		return s, true
	case string:
		switch s {
		case "on":
			return true, true
		case "off":
			return false, true
		}
	}
	return false, false
}

// switchValue encodes on/off in the same type as the device's current value.
func switchValue(current any, on bool) any {
	if _, isBool := current.(bool); isBool {
		return on
	}
	if on {
		return "on"
	}
	return "off"
}

// number parses a JSON number or a numeric string.
func number(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		return f, err == nil
	}
	return 0, false
}
