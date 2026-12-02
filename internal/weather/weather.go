// Package weather keeps hourly weather at the home from Open-Meteo (free, no
// key): air temperature, humidity, wind, solar radiation and cloud cover.
// Together with the meter and the indoor thermometers it lets heating be
// compared between winters regardless of the weather.
//
// The log is an append-only CSV, one line per hour:
//
//	unix,temp °C,humidity %,wind m/s,radiation W/m²,cloud %
package weather

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Hour is the weather of one hour (radiation is the hour's mean).
type Hour struct {
	T         time.Time
	Temp      float64 // °C at 2 m
	Humidity  float64 // %
	Wind      float64 // m/s at 10 m
	Radiation float64 // W/m², shortwave
	Cloud     float64 // %
}

// Log is safe for concurrent use.
type Log struct {
	path  string
	mu    sync.Mutex
	hours map[int64]Hour
}

// OpenLog loads the log; a missing file means it is empty.
func OpenLog(path string) (*Log, error) {
	l := &Log{path: path, hours: map[int64]Hour{}}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		p := strings.Split(line, ",")
		if len(p) != 6 {
			return nil, fmt.Errorf("%s:%d: bad line", path, n)
		}
		sec, err := strconv.ParseInt(p[0], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("%s:%d: bad time", path, n)
		}
		var v [5]float64
		for i := range v {
			if v[i], err = strconv.ParseFloat(p[i+1], 64); err != nil {
				return nil, fmt.Errorf("%s:%d: bad value", path, n)
			}
		}
		l.hours[sec] = Hour{T: time.Unix(sec, 0), Temp: v[0], Humidity: v[1], Wind: v[2], Radiation: v[3], Cloud: v[4]}
	}
	return l, sc.Err()
}

// Add appends hours not yet in the log and returns how many were new.
func (l *Log) Add(hours []Hour) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var sb strings.Builder
	var fresh []Hour
	for _, h := range hours {
		if _, ok := l.hours[h.T.Unix()]; ok {
			continue
		}
		fresh = append(fresh, h)
		fmt.Fprintf(&sb, "%d,%.1f,%.0f,%.1f,%.0f,%.0f\n", h.T.Unix(), h.Temp, h.Humidity, h.Wind, h.Radiation, h.Cloud)
	}
	if len(fresh) == 0 {
		return 0, nil
	}
	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return 0, err
	}
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	if _, err := f.WriteString(sb.String()); err != nil {
		return 0, err
	}
	for _, h := range fresh {
		l.hours[h.T.Unix()] = h
	}
	return len(fresh), nil
}

// Day summarizes one local day.
type Day struct {
	Start    time.Time // local midnight
	Hours    int       // hours with data; 0 = no data
	Temp     float64   // mean °C
	Humidity float64   // mean %
	Wind     float64   // mean m/s
	Sun      float64   // solar energy, kWh/m²
	Cloud    float64   // mean %
	TempMin  float64
	TempMax  float64
	WindMax  float64
}

// Days summarizes every local day overlapping [from, to) (hours inside the range only).
func (l *Log) Days(from, to time.Time, loc *time.Location) []Day {
	l.mu.Lock()
	defer l.mu.Unlock()
	f := from.In(loc)
	var out []Day
	for d := time.Date(f.Year(), f.Month(), f.Day(), 0, 0, 0, 0, loc); d.Before(to); d = d.AddDate(0, 0, 1) {
		day := Day{Start: d}
		a, b := d, d.AddDate(0, 0, 1)
		if a.Before(from) {
			a = from
		}
		if b.After(to) {
			b = to
		}
		var keys []int64
		for k := range l.hours {
			if t := time.Unix(k, 0); !t.Before(a) && t.Before(b) {
				keys = append(keys, k)
			}
		}
		sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
		for i, k := range keys {
			h := l.hours[k]
			if i == 0 || h.Temp < day.TempMin {
				day.TempMin = h.Temp
			}
			if i == 0 || h.Temp > day.TempMax {
				day.TempMax = h.Temp
			}
			if h.Wind > day.WindMax {
				day.WindMax = h.Wind
			}
			day.Temp += h.Temp
			day.Humidity += h.Humidity
			day.Wind += h.Wind
			day.Cloud += h.Cloud
			day.Sun += h.Radiation / 1000
			day.Hours++
		}
		if n := float64(day.Hours); n > 0 {
			day.Temp /= n
			day.Humidity /= n
			day.Wind /= n
			day.Cloud /= n
		}
		out = append(out, day)
	}
	return out
}

// Client fetches hourly weather for a point.
type Client struct {
	Lat, Lon float64
	BaseURL  string // default https://api.open-meteo.com
	HTTP     *http.Client
}

// Fetch returns hourly weather from pastDays ago (at most 92) to the end of today (UTC).
func (c *Client) Fetch(ctx context.Context, pastDays int) ([]Hour, error) {
	base := c.BaseURL
	if base == "" {
		base = "https://api.open-meteo.com"
	}
	q := url.Values{
		"latitude":        {strconv.FormatFloat(c.Lat, 'f', 4, 64)},
		"longitude":       {strconv.FormatFloat(c.Lon, 'f', 4, 64)},
		"hourly":          {"temperature_2m,relative_humidity_2m,wind_speed_10m,shortwave_radiation,cloud_cover"},
		"wind_speed_unit": {"ms"},
		"timeformat":      {"unixtime"},
		"past_days":       {strconv.Itoa(pastDays)},
		"forecast_days":   {"1"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/forecast?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("open-meteo: %s: %.200s", resp.Status, body)
	}
	var data struct {
		Hourly struct {
			Time      []int64    `json:"time"`
			Temp      []*float64 `json:"temperature_2m"`
			Humidity  []*float64 `json:"relative_humidity_2m"`
			Wind      []*float64 `json:"wind_speed_10m"`
			Radiation []*float64 `json:"shortwave_radiation"`
			Cloud     []*float64 `json:"cloud_cover"`
		} `json:"hourly"`
	}
	if err := json.Unmarshal(body, &data); err != nil {
		return nil, fmt.Errorf("open-meteo: %w", err)
	}
	h := data.Hourly
	var out []Hour
	for i, t := range h.Time {
		v := [5]*float64{at(h.Temp, i), at(h.Humidity, i), at(h.Wind, i), at(h.Radiation, i), at(h.Cloud, i)}
		if v[0] == nil || v[1] == nil || v[2] == nil || v[3] == nil || v[4] == nil {
			continue // not available (yet)
		}
		out = append(out, Hour{T: time.Unix(t, 0), Temp: *v[0], Humidity: *v[1], Wind: *v[2], Radiation: *v[3], Cloud: *v[4]})
	}
	return out, nil
}

func at(s []*float64, i int) *float64 {
	if i < len(s) {
		return s[i]
	}
	return nil
}

// Sync stores past hours (whole hours before now) that are not in the log yet.
func Sync(ctx context.Context, l *Log, c *Client, pastDays int, now time.Time) (int, error) {
	hours, err := c.Fetch(ctx, pastDays)
	if err != nil {
		return 0, err
	}
	cut := now.Truncate(time.Hour)
	var past []Hour
	for _, h := range hours {
		if h.T.Before(cut) {
			past = append(past, h)
		}
	}
	return l.Add(past)
}

// Run syncs at start (backfilling the last 92 days) and then every interval.
func Run(ctx context.Context, l *Log, c *Client, interval time.Duration, log *slog.Logger) {
	pastDays := 92
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		rctx, cancel := context.WithTimeout(ctx, time.Minute)
		n, err := Sync(rctx, l, c, pastDays, time.Now())
		cancel()
		if err != nil {
			log.Warn("weather sync failed", "err", err)
		} else {
			if n > 0 {
				log.Info("weather synced", "new_hours", n)
			}
			pastDays = 3 // later runs only fill recent gaps
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
