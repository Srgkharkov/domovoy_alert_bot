package home

import (
	"context"
	"errors"
	"fmt"

	"github.com/srgkharkov/domovoy_alert_bot/internal/esp"
)

// ESPHub is the subset of esp.Hub used by the ESP home adapter.
type ESPHub interface {
	Devices(homeID string) []esp.Device
	SetClimate(ctx context.Context, homeID, deviceID string, cmd esp.ClimateCommand) error
}

// ESP adapts ESP32 devices connected to the bot's WebSocket hub to a Home.
type ESP struct {
	hub      ESPHub
	id, name string
}

// NewESP creates a Home backed by ESP32 devices authorized for home id.
func NewESP(hub ESPHub, id, name string) *ESP {
	return &ESP{hub: hub, id: id, name: name}
}

func (e *ESP) ID() string   { return e.id }
func (e *ESP) Name() string { return e.name }

func (e *ESP) Devices(_ context.Context) ([]Device, error) {
	list := e.hub.Devices(e.id)
	out := make([]Device, 0, len(list))
	for _, d := range list {
		model := d.Model
		if model == "" {
			model = "ESP32"
		}
		out = append(out, Device{Name: d.Name, Model: model, Online: d.Online})
	}
	return out, nil
}

type sensorMeta struct {
	label    string
	unit     string
	decimals int
}

var knownESPSensors = map[string]sensorMeta{
	"indoor_coil":    {label: "теплообм. внутр.", unit: "°C", decimals: 1},
	"outdoor_temp":   {label: "улица", unit: "°C", decimals: 1},
	"outdoor_coil":   {label: "теплообм. внеш.", unit: "°C", decimals: 1},
	"defrost_temp":   {label: "оттайка", unit: "°C", decimals: 1},
	"suction_temp":   {label: "всасывание", unit: "°C", decimals: 1},
	"discharge_temp": {label: "нагнетание", unit: "°C", decimals: 1},
	"compressor_hz":  {label: "компрессор", unit: "Гц", decimals: 0},
	"compressor_a":   {label: "ток", unit: "А", decimals: 1},
	"eev_pct":        {label: "ЭРВ", unit: "%", decimals: 0},
	"power_w":        {label: "мощность", unit: "Вт", decimals: 0},
	"humidity":       {label: "влажность", unit: "%", decimals: 0},
}

// Readings returns room temperature and diagnostic/service metrics of each ESP device.
func (e *ESP) Readings(_ context.Context) ([]Reading, error) {
	var out []Reading
	for _, d := range e.hub.Devices(e.id) {
		if d.Climate != nil && d.Climate.Room != nil {
			out = append(out, Reading{
				DeviceID: d.ID,
				Device:   d.Name,
				Online:   d.Online,
				Kind:     Temperature,
				Value:    *d.Climate.Room,
			})
		}
		for _, s := range d.Sensors {
			meta, ok := knownESPSensors[s.Key]
			if !ok {
				label := s.Label
				if label == "" {
					label = s.Key
				}
				meta = sensorMeta{label: label, unit: s.Unit, decimals: 1}
			}
			out = append(out, Reading{
				DeviceID: d.ID + ":srv",
				Device:   d.Name,
				Online:   d.Online,
				Kind:     Diagnostic,
				Value:    s.Value,
				Label:    meta.label,
				Unit:     meta.unit,
				Decimals: meta.decimals,
			})
		}
	}
	return out, nil
}

// Switches exposes ESP air conditioners as settings-panel entries on /control.
func (e *ESP) Switches(_ context.Context) ([]Switch, error) {
	var out []Switch
	for _, d := range e.hub.Devices(e.id) {
		if d.Climate == nil && !d.HasCapability("climate") {
			continue
		}
		var mode string
		var on bool
		if d.Climate != nil {
			mode, on = d.Climate.Mode, d.Climate.Power
		}
		label := ModeIcon(mode) + " " + d.Name
		if !d.Online {
			label += " (нет связи)"
		}
		out = append(out, Switch{ID: d.ID, Label: label, On: on, Settings: true})
	}
	return out, nil
}

// SetSwitch turns an ESP air conditioner on or off.
func (e *ESP) SetSwitch(ctx context.Context, id string, on bool) error {
	return e.SetClimate(ctx, id, ClimateChange{Power: &on})
}

// Climates returns the current state of all ESP air conditioners in the home.
func (e *ESP) Climates(_ context.Context) ([]Climate, error) {
	var out []Climate
	for _, d := range e.hub.Devices(e.id) {
		if d.Climate == nil && !d.HasCapability("climate") {
			continue
		}
		cl := Climate{
			ID:     d.ID,
			Name:   d.Name,
			Online: d.Online,
			Min:    16,
			Max:    30,
		}
		if d.Climate != nil {
			cl.On = d.Climate.Power
			cl.Mode = d.Climate.Mode
			cl.Target = d.Climate.Target
			if d.Climate.Room != nil {
				cl.Room = *d.Climate.Room
				cl.HasRoom = true
			}
			if d.Climate.Min > 0 {
				cl.Min = d.Climate.Min
			}
			if d.Climate.Max > 0 {
				cl.Max = d.Climate.Max
			}
		}
		out = append(out, cl)
	}
	return out, nil
}

// SetClimate sends a command to an ESP air conditioner and maps offline/timeout
// errors so the bot's retry loop can repeat them.
func (e *ESP) SetClimate(ctx context.Context, id string, ch ClimateChange) error {
	if ch.Mode != "" {
		switch ch.Mode {
		case ModeCool, ModeHeat, ModeDry, ModeFan, ModeAuto:
		default:
			return fmt.Errorf("unknown mode %q", ch.Mode)
		}
	}
	if ch.Power == nil && ch.Mode == "" && ch.Target == nil {
		return nil
	}
	err := e.hub.SetClimate(ctx, e.id, id, esp.ClimateCommand{
		Power:  ch.Power,
		Mode:   ch.Mode,
		Target: ch.Target,
	})
	if errors.Is(err, esp.ErrOffline) {
		return ErrOffline
	}
	if errors.Is(err, esp.ErrNotConfirmed) {
		return fmt.Errorf("%w: %v", ErrNotConfirmed, err)
	}
	return err
}
