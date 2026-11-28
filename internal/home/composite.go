package home

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Composite is one physical house served by several clouds, e.g. Tuya
// sensors and eWeLink relays in the same country house. It takes the ID and
// name of its first part.
type Composite struct {
	parts []Home
}

func NewComposite(parts ...Home) *Composite { return &Composite{parts: parts} }

// Merge adds part to the home with the given ID: a Composite grows, any other
// home becomes a Composite. ok is false if no home has that ID.
func Merge(homes []Home, homeID string, part Home) ([]Home, bool) {
	for i, h := range homes {
		if h.ID() != homeID {
			continue
		}
		if c, isComposite := h.(*Composite); isComposite {
			c.parts = append(c.parts, part)
		} else {
			homes[i] = NewComposite(h, part)
		}
		return homes, true
	}
	return homes, false
}

func (c *Composite) ID() string   { return c.parts[0].ID() }
func (c *Composite) Name() string { return c.parts[0].Name() }

// Devices merges devices of all parts. A part that fails is shown as one
// offline entry, so a flaky cloud does not hide the rest of the house.
func (c *Composite) Devices(ctx context.Context) ([]Device, error) {
	var out []Device
	var errs []error
	for _, p := range c.parts {
		ds, err := p.Devices(ctx)
		if err != nil {
			errs = append(errs, err)
			out = append(out, Device{Name: "⚠️ " + p.Name(), Model: "облако не отвечает"})
			continue
		}
		out = append(out, ds...)
	}
	if len(errs) == len(c.parts) {
		return nil, errors.Join(errs...)
	}
	return out, nil
}

// Readings merges readings; failing parts are skipped unless all fail.
func (c *Composite) Readings(ctx context.Context) ([]Reading, error) {
	var out []Reading
	var errs []error
	supported := false
	for _, p := range c.parts {
		rs, err := p.Readings(ctx)
		if errors.Is(err, ErrNotSupported) {
			continue
		}
		supported = true
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out = append(out, rs...)
	}
	if !supported {
		return nil, ErrNotSupported
	}
	if len(out) == 0 && len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	sortReadings(out)
	return out, nil
}

// Switches merges switches of parts implementing Switcher. IDs are prefixed
// with the part index: "<i>:<part switch id>". Failing parts are skipped
// unless all fail.
func (c *Composite) Switches(ctx context.Context) ([]Switch, error) {
	var out []Switch
	var errs []error
	switchers := 0
	for i, p := range c.parts {
		sw, ok := p.(Switcher)
		if !ok {
			continue
		}
		switchers++
		list, err := sw.Switches(ctx)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, s := range list {
			s.ID = strconv.Itoa(i) + ":" + s.ID
			out = append(out, s)
		}
	}
	if switchers > 0 && len(errs) == switchers {
		return nil, errors.Join(errs...)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out, nil
}

func (c *Composite) SetSwitch(ctx context.Context, id string, on bool) error {
	idx, rest, ok := strings.Cut(id, ":")
	i, err := strconv.Atoi(idx)
	if !ok || err != nil || i < 0 || i >= len(c.parts) {
		return fmt.Errorf("bad switch id %q", id)
	}
	sw, ok := c.parts[i].(Switcher)
	if !ok {
		return fmt.Errorf("switch %q: part has no switches", id)
	}
	return sw.SetSwitch(ctx, rest, on)
}

func sortReadings(rs []Reading) {
	sort.SliceStable(rs, func(i, j int) bool {
		if rs[i].Device != rs[j].Device {
			return rs[i].Device < rs[j].Device
		}
		return rs[i].Kind < rs[j].Kind
	})
}
