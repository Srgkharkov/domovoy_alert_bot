package esp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

type persistedDevices struct {
	Devices []Device `json:"devices"`
}

func loadDevices(path string) ([]Device, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var data persistedDevices
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return data.Devices, nil
}

// saveDevices writes the device registry atomically (tmp + rename).
func saveDevices(path string, devices []Device) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(persistedDevices{Devices: devices}, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
