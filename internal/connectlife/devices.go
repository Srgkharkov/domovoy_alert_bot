package connectlife

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// Appliance is a ConnectLife device. StatusList holds string properties,
// e.g. for air conditioners (type 009): t_power "0"/"1", t_temp (set point),
// f_temp_in (room temperature), t_work_mode.
type Appliance struct {
	DeviceID     string            `json:"deviceId"`
	PUID         string            `json:"puid"`
	Name         string            `json:"deviceNickName"`
	TypeCode     string            `json:"deviceTypeCode"`
	FeatureName  string            `json:"deviceFeatureName"`
	OfflineState int               `json:"offlineState"` // 1 = online
	RoomName     string            `json:"roomName"`
	Status       map[string]string `json:"-"`
}

// Online reports whether the appliance is connected to the cloud.
func (a Appliance) Online() bool { return a.OfflineState == 1 }

// Appliances lists devices of the account with their current status.
func (c *Client) Appliances(ctx context.Context) ([]Appliance, error) {
	res, err := c.gatewayCall(ctx, http.MethodGet, "/clife-svc/pu/get_device_status_list", nil)
	if err != nil {
		return nil, err
	}
	var body struct {
		DeviceList []json.RawMessage `json:"deviceList"`
	}
	if err := json.Unmarshal(res, &body); err != nil {
		return nil, fmt.Errorf("connectlife device list: %w", err)
	}
	out := make([]Appliance, 0, len(body.DeviceList))
	for _, raw := range body.DeviceList {
		var a Appliance
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, fmt.Errorf("connectlife device: %w", err)
		}
		// Status values are strings, sometimes numbers: normalize to strings.
		var st struct {
			StatusList map[string]any `json:"statusList"`
		}
		_ = json.Unmarshal(raw, &st)
		a.Status = map[string]string{}
		for k, v := range st.StatusList {
			a.Status[k] = fmt.Sprint(v)
		}
		out = append(out, a)
	}
	return out, nil
}

// SetProperties changes appliance properties, e.g. {"t_power": "1"}.
func (c *Client) SetProperties(ctx context.Context, puid string, props map[string]string) error {
	p := make(map[string]any, len(props))
	for k, v := range props {
		p[k] = v
	}
	_, err := c.gatewayCall(ctx, http.MethodPost, "/device/pu/property/set", map[string]any{
		"puid": puid, "properties": p,
	})
	return err
}
