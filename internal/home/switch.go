package home

import "context"

// Switch is one on/off channel (relay, plug, valve) shown on the light panel.
type Switch struct {
	ID    string // opaque, unique within the home; fits in Telegram callback data
	Label string
	On    bool
}

// Switcher is implemented by homes whose switches the bot can toggle.
// Offline devices are not returned.
type Switcher interface {
	Switches(ctx context.Context) ([]Switch, error)
	SetSwitch(ctx context.Context, id string, on bool) error
}
