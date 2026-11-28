// Package schedule stores simple daily scenarios ("at 00:00 turn the AC on,
// heat, 30 °C") and decides when they are due. Running them is up to the bot.
package schedule

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"
)

// Action kinds.
const (
	KindClimate = "climate" // air conditioner: power, mode, set point
	KindSwitch  = "switch"  // relay, plug, valve: on/off
)

// Action is what a scenario does to one device.
type Action struct {
	Kind   string `json:"kind"`
	Ref    string `json:"ref"`    // short device reference within the home
	Device string `json:"device"` // display name at creation time
	On     bool   `json:"on"`
	Mode   string `json:"mode,omitempty"`   // climate only
	Target int    `json:"target,omitempty"` // climate only, °C
}

// Scenario runs an action every day at a local time of its home.
type Scenario struct {
	ID        string `json:"id"`
	HomeID    string `json:"home_id"`
	ChatID    int64  `json:"chat_id"` // where results are reported
	Time      string `json:"time"`    // "HH:MM"; "" until the user sets it
	Enabled   bool   `json:"enabled"`
	Action    Action `json:"action"`
	LastRun   string `json:"last_run,omitempty"` // local date "2006-01-02" of the last run
	CreatedBy string `json:"created_by,omitempty"`
}

// ParseTime accepts "0:00", "00:00", "7.55", "7 55" and returns "HH:MM".
func ParseTime(s string) (string, bool) {
	var h, m int
	for _, sep := range []string{":", ".", " ", "-"} {
		if n, err := fmt.Sscanf(s, "%d"+sep+"%d", &h, &m); err == nil && n == 2 {
			if h >= 0 && h < 24 && m >= 0 && m < 60 {
				return fmt.Sprintf("%02d:%02d", h, m), true
			}
			return "", false
		}
	}
	return "", false
}

// Due reports whether s should run at now: enabled, its time has come today
// (in loc) within window, and it has not run today. dateKey is today's local
// date, to be stored in LastRun once started.
func Due(s Scenario, now time.Time, loc *time.Location, window time.Duration) (dateKey string, ok bool) {
	if !s.Enabled || s.Time == "" {
		return "", false
	}
	local := now.In(loc)
	h, _ := strconv.Atoi(s.Time[:2])
	m, _ := strconv.Atoi(s.Time[3:])
	at := time.Date(local.Year(), local.Month(), local.Day(), h, m, 0, 0, loc)
	dateKey = local.Format("2006-01-02")
	if local.Before(at) || local.Sub(at) >= window || s.LastRun == dateKey {
		return "", false
	}
	return dateKey, true
}

// Store keeps scenarios in a JSON file. It is safe for concurrent use.
type Store struct {
	path string
	mu   sync.Mutex
	list map[string]Scenario
	seq  int
}

// Open loads scenarios from path; a missing file means none yet.
func Open(path string) (*Store, error) {
	s := &Store{path: path, list: map[string]Scenario{}}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	var data struct {
		Seq       int        `json:"seq"`
		Scenarios []Scenario `json:"scenarios"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	s.seq = data.Seq
	for _, sc := range data.Scenarios {
		s.list[sc.ID] = sc
	}
	return s, nil
}

// Add stores a new scenario and returns it with an ID.
func (s *Store) Add(sc Scenario) (Scenario, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	sc.ID = strconv.FormatInt(int64(s.seq), 36)
	s.list[sc.ID] = sc
	return sc, s.save()
}

// Get returns a scenario by ID.
func (s *Store) Get(id string) (Scenario, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sc, ok := s.list[id]
	return sc, ok
}

// Update changes a scenario in place; fn gets a pointer to a copy.
func (s *Store) Update(id string, fn func(*Scenario)) (Scenario, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sc, ok := s.list[id]
	if !ok {
		return Scenario{}, fmt.Errorf("scenario %s not found", id)
	}
	fn(&sc)
	sc.ID = id
	s.list[id] = sc
	return sc, s.save()
}

// Delete removes a scenario.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.list, id)
	return s.save()
}

// List returns scenarios of a home ("" = all), sorted by time.
func (s *Store) List(homeID string) []Scenario {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Scenario
	for _, sc := range s.list {
		if homeID == "" || sc.HomeID == homeID {
			out = append(out, sc)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Time != out[j].Time {
			return out[i].Time < out[j].Time
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// save writes atomically (tmp + rename) with 0600. Caller holds s.mu.
func (s *Store) save() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	list := make([]Scenario, 0, len(s.list))
	for _, sc := range s.list {
		list = append(list, sc)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	raw, err := json.MarshalIndent(map[string]any{"seq": s.seq, "scenarios": list}, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
