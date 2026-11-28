package ewelink

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
)

// Family is a home in the eWeLink app.
type Family struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Device is an eWeLink device ("thing" of item type 1 or 2).
type Device struct {
	ID       string         `json:"deviceid"`
	Name     string         `json:"name"`
	Online   bool           `json:"online"`
	Model    string         `json:"productModel"`
	Brand    string         `json:"brandName"`
	FamilyID string         `json:"-"`
	Params   map[string]any `json:"params"` // switch, switches, power, currentTemperature, ...
}

// Families lists homes of the account.
func (c *Client) Families(ctx context.Context) ([]Family, error) {
	var res struct {
		FamilyList []Family `json:"familyList"`
	}
	if err := c.get(ctx, "/v2/family", nil, &res); err != nil {
		return nil, err
	}
	return res.FamilyList, nil
}

// Devices lists devices of a family (all families if familyID is empty).
func (c *Client) Devices(ctx context.Context, familyID string) ([]Device, error) {
	q := url.Values{"num": {"0"}}
	if familyID != "" {
		q.Set("familyid", familyID)
	}
	var res struct {
		ThingList []struct {
			ItemType int             `json:"itemType"` // 1 own device, 2 shared, 3 group
			ItemData json.RawMessage `json:"itemData"`
		} `json:"thingList"`
	}
	if err := c.get(ctx, "/v2/device/thing", q, &res); err != nil {
		return nil, err
	}
	var out []Device
	for _, t := range res.ThingList {
		if t.ItemType != 1 && t.ItemType != 2 {
			continue
		}
		var d Device
		if err := json.Unmarshal(t.ItemData, &d); err != nil {
			return nil, fmt.Errorf("decode device: %w", err)
		}
		var fam struct {
			Family struct {
				ID string `json:"familyid"`
			} `json:"family"`
		}
		_ = json.Unmarshal(t.ItemData, &fam)
		d.FamilyID = fam.Family.ID
		out = append(out, d)
	}
	return out, nil
}

// SetParams changes device state, e.g. {"switch": "on"} or
// {"switches": [{"switch": "off", "outlet": 0}]}.
func (c *Client) SetParams(ctx context.Context, deviceID string, params map[string]any) error {
	body := map[string]any{"type": 1, "id": deviceID, "params": params}
	return c.post(ctx, "/v2/device/thing/status", body, nil)
}
