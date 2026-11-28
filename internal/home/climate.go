package home

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// Climate modes.
const (
	ModeCool = "cool"
	ModeHeat = "heat"
	ModeDry  = "dry"
	ModeFan  = "fan"
	ModeAuto = "auto"
)

// Modes in display order.
var Modes = []string{ModeCool, ModeHeat, ModeDry, ModeFan, ModeAuto}

// Climate is the state of an air conditioner.
type Climate struct {
	ID       string // opaque, unique within the home
	Name     string
	Online   bool
	On       bool
	Mode     string  // one of Modes, "" if unknown
	Target   float64 // set point, °C
	Room     float64 // room temperature, °C (0 if unknown)
	HasRoom  bool
	Min, Max float64 // set point limits
}

// ClimateChange is a command; nil/empty fields are left as they are.
type ClimateChange struct {
	Power  *bool
	Mode   string
	Target *float64
}

// Describe returns a short Russian description of the change, e.g. "режим 🔥 тепло".
func (c ClimateChange) Describe() string {
	var parts []string
	if c.Power != nil {
		if *c.Power {
			parts = append(parts, "включить")
		} else {
			parts = append(parts, "выключить")
		}
	}
	if c.Mode != "" {
		parts = append(parts, "режим "+ModeLabel(c.Mode))
	}
	if c.Target != nil {
		parts = append(parts, fmt.Sprintf("%g °C", *c.Target))
	}
	return strings.Join(parts, ", ")
}

// ModeIcon is the emoji of a mode; "🌀" if the mode is unknown.
func ModeIcon(m string) string {
	switch m {
	case ModeCool:
		return "❄️"
	case ModeHeat:
		return "🔥"
	case ModeDry:
		return "💧"
	case ModeFan:
		return "💨"
	case ModeAuto:
		return "🅰️"
	}
	return "🌀"
}

// ModeLabel is the display name of a mode.
func ModeLabel(m string) string {
	names := map[string]string{ModeCool: "холод", ModeHeat: "тепло", ModeDry: "осушение", ModeFan: "вентилятор", ModeAuto: "авто"}
	if n, ok := names[m]; ok {
		return ModeIcon(m) + " " + n
	}
	return "?"
}

// Climater is implemented by homes with air conditioners.
type Climater interface {
	Climates(ctx context.Context) ([]Climate, error)
	// SetClimate applies a change. Unreliable clouds return errors for
	// which Unreachable is true; the caller may retry.
	SetClimate(ctx context.Context, id string, ch ClimateChange) error
}

// Hisense t_work_mode values (Connectlife-LLC/HomeAssistantPlugin, type 009).
var (
	hisenseModes   = map[string]string{"0": ModeFan, "1": ModeHeat, "2": ModeCool, "3": ModeDry, "4": ModeAuto}
	hisenseModeIDs = map[string]string{ModeFan: "0", ModeHeat: "1", ModeCool: "2", ModeDry: "3", ModeAuto: "4"}
)

// Climates returns air conditioners.
func (c *ConnectLife) Climates(ctx context.Context) ([]Climate, error) {
	list, err := c.appliances(ctx)
	if err != nil {
		return nil, err
	}
	var out []Climate
	for _, a := range list {
		if a.TypeCode != acType {
			continue
		}
		cl := Climate{
			ID: a.PUID, Name: a.Name, Online: a.Online(),
			On: a.Status["t_power"] == "1", Mode: hisenseModes[a.Status["t_work_mode"]],
			// Set point range of Hisense split ACs (type 009): "16~32" °C
			// in the device description of Connectlife-LLC/HomeAssistantPlugin.
			Min: 16, Max: 32,
		}
		cl.Target, _ = number(a.Status["t_temp"])
		cl.Room, cl.HasRoom = number(a.Status["f_temp_in"])
		out = append(out, cl)
	}
	return out, nil
}

// SetClimate sends the change and verifies it (see command).
func (c *ConnectLife) SetClimate(ctx context.Context, puid string, ch ClimateChange) error {
	props := map[string]string{}
	if ch.Power != nil {
		props["t_power"] = map[bool]string{true: "1", false: "0"}[*ch.Power]
	}
	if ch.Mode != "" {
		id, ok := hisenseModeIDs[ch.Mode]
		if !ok {
			return fmt.Errorf("unknown mode %q", ch.Mode)
		}
		props["t_work_mode"] = id
	}
	if ch.Target != nil {
		props["t_temp"] = strconv.Itoa(int(*ch.Target))
	}
	if len(props) == 0 {
		return nil
	}
	return c.command(ctx, puid, props)
}

// Climates merges air conditioners of parts implementing Climater.
func (c *Composite) Climates(ctx context.Context) ([]Climate, error) {
	var out []Climate
	var errs []error
	n := 0
	for i, p := range c.parts {
		cl, ok := p.(Climater)
		if !ok {
			continue
		}
		n++
		list, err := cl.Climates(ctx)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, x := range list {
			x.ID = strconv.Itoa(i) + ":" + x.ID
			out = append(out, x)
		}
	}
	if n > 0 && len(errs) == n {
		return nil, errs[0]
	}
	return out, nil
}

func (c *Composite) SetClimate(ctx context.Context, id string, ch ClimateChange) error {
	idx, rest, ok := strings.Cut(id, ":")
	i, err := strconv.Atoi(idx)
	if !ok || err != nil || i < 0 || i >= len(c.parts) {
		return fmt.Errorf("bad climate id %q", id)
	}
	cl, ok := c.parts[i].(Climater)
	if !ok {
		return fmt.Errorf("climate %q: part has no air conditioners", id)
	}
	return cl.SetClimate(ctx, rest, ch)
}
