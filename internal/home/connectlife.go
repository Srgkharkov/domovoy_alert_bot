package home

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/srgkharkov/domovoy_alert_bot/internal/connectlife"
)

// ErrNotConfirmed: the command was sent, but the device state did not change.
var ErrNotConfirmed = errors.New("команда отправлена, но устройство не подтвердило выполнение")

// ConnectLifeAPI is the subset of the ConnectLife client used here.
type ConnectLifeAPI interface {
	Appliances(ctx context.Context) ([]connectlife.Appliance, error)
	SetProperties(ctx context.Context, puid string, props map[string]string) error
}

// acType is the ConnectLife device type code of air conditioners.
const acType = "009"

// ConnectLife adapts Hisense ConnectLife appliances (air conditioners) to a home.
//
// The ConnectLife cloud is flaky: an appliance often shows offline for a few
// seconds and commands are acknowledged but not executed. So reads are
// retried, and every command is verified after VerifyDelay and re-sent once.
type ConnectLife struct {
	api      ConnectLifeAPI
	id, name string

	ReadAttempts int           // reads while any appliance looks offline
	ReadDelay    time.Duration // pause between such reads
	SendAttempts int           // command attempts
	VerifyDelay  time.Duration // wait before checking that a command took effect
	sleep        func(ctx context.Context, d time.Duration) error
}

func NewConnectLife(api ConnectLifeAPI, id, name string) *ConnectLife {
	return &ConnectLife{
		api: api, id: id, name: name,
		ReadAttempts: 3, ReadDelay: 3 * time.Second,
		SendAttempts: 2, VerifyDelay: 15 * time.Second,
		sleep: sleepCtx,
	}
}

func (c *ConnectLife) ID() string   { return c.id }
func (c *ConnectLife) Name() string { return c.name }

// appliances reads the list, re-reading while an appliance looks offline or
// the request fails; the last result wins.
func (c *ConnectLife) appliances(ctx context.Context) ([]connectlife.Appliance, error) {
	var list []connectlife.Appliance
	var err error
	for attempt := 1; attempt <= c.ReadAttempts; attempt++ {
		list, err = c.api.Appliances(ctx)
		if err == nil && allOnline(list) {
			return list, nil
		}
		if attempt < c.ReadAttempts {
			if serr := c.sleep(ctx, c.ReadDelay); serr != nil {
				break
			}
		}
	}
	if err != nil && list == nil {
		return nil, err
	}
	return list, nil
}

func allOnline(list []connectlife.Appliance) bool {
	for _, a := range list {
		if !a.Online() {
			return false
		}
	}
	return true
}

func (c *ConnectLife) Devices(ctx context.Context) ([]Device, error) {
	list, err := c.appliances(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Device, 0, len(list))
	for _, a := range list {
		model := "Hisense ConnectLife"
		if a.TypeCode == acType {
			model = "кондиционер Hisense"
		}
		out = append(out, Device{Name: a.Name, Model: model, Online: a.Online()})
	}
	return out, nil
}

// Readings: room temperature of air conditioners.
func (c *ConnectLife) Readings(ctx context.Context) ([]Reading, error) {
	list, err := c.appliances(ctx)
	if err != nil {
		return nil, err
	}
	var out []Reading
	for _, a := range list {
		if v, ok := number(a.Status["f_temp_in"]); ok && a.TypeCode == acType {
			out = append(out, Reading{DeviceID: a.DeviceID, Device: a.Name, Online: a.Online(), Kind: Temperature, Value: v})
		}
	}
	return out, nil
}

// Switches: power of air conditioners. Offline ones stay on the panel (the
// cloud often reports them offline by mistake), marked in the label.
func (c *ConnectLife) Switches(ctx context.Context) ([]Switch, error) {
	list, err := c.appliances(ctx)
	if err != nil {
		return nil, err
	}
	var out []Switch
	for _, a := range list {
		if a.TypeCode != acType {
			continue
		}
		label := "❄️ " + a.Name
		if !a.Online() {
			label += " (нет связи)"
		}
		out = append(out, Switch{ID: a.PUID, Label: label, On: a.Status["t_power"] == "1"})
	}
	return out, nil
}

// SetSwitch sends the power command, waits VerifyDelay, checks the state and
// re-sends if needed. Returns ErrNotConfirmed if the state never changed.
func (c *ConnectLife) SetSwitch(ctx context.Context, puid string, on bool) error {
	want := "0"
	if on {
		want = "1"
	}
	var lastErr error
	for attempt := 1; attempt <= c.SendAttempts; attempt++ {
		if err := c.api.SetProperties(ctx, puid, map[string]string{"t_power": want}); err != nil {
			lastErr = err
		}
		if err := c.sleep(ctx, c.VerifyDelay); err != nil {
			return err
		}
		list, err := c.api.Appliances(ctx)
		if err != nil {
			lastErr = err
			continue
		}
		for _, a := range list {
			if a.PUID == puid && a.Status["t_power"] == want {
				return nil
			}
		}
	}
	if lastErr != nil {
		return fmt.Errorf("%w: %v", ErrNotConfirmed, lastErr)
	}
	return ErrNotConfirmed
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
