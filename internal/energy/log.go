package energy

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Sample is a cumulative meter reading.
type Sample struct {
	T   time.Time
	KWh float64
}

// Log is an append-only CSV of meter samples ("unix_seconds,kwh"). Usage
// between any two moments is the difference of the cumulative counter,
// linearly interpolated between samples, so gaps (bot down, cloud offline)
// are spread evenly instead of lost. It is safe for concurrent use.
type Log struct {
	path    string
	mu      sync.Mutex
	samples []Sample
}

// OpenLog loads samples from path; a missing file means none yet.
func OpenLog(path string) (*Log, error) {
	l := &Log{path: path}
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
		ts, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), ",")
		if !ok {
			continue
		}
		sec, err1 := strconv.ParseInt(ts, 10, 64)
		kwh, err2 := strconv.ParseFloat(v, 64)
		if err1 != nil || err2 != nil {
			return nil, fmt.Errorf("%s:%d: bad line", path, n)
		}
		l.samples = append(l.samples, Sample{T: time.Unix(sec, 0), KWh: kwh})
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	sort.Slice(l.samples, func(i, j int) bool { return l.samples[i].T.Before(l.samples[j].T) })
	return l, nil
}

// Add appends a sample. Readings that go backwards (meter replaced or reset)
// are rejected: they would produce negative usage.
func (l *Log) Add(s Sample) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n := len(l.samples); n > 0 {
		last := l.samples[n-1]
		if !s.T.After(last.T) {
			return nil
		}
		if s.KWh < last.KWh {
			return fmt.Errorf("meter went backwards: %.2f -> %.2f kWh", last.KWh, s.KWh)
		}
	}
	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := fmt.Fprintf(f, "%d,%.3f\n", s.T.Unix(), s.KWh); err != nil {
		return err
	}
	l.samples = append(l.samples, s)
	return nil
}

// Span returns the first and last sample times; ok is false without samples.
func (l *Log) Span() (first, last Sample, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.samples) == 0 {
		return Sample{}, Sample{}, false
	}
	return l.samples[0], l.samples[len(l.samples)-1], true
}

// at is the interpolated counter at t, clamped to the recorded range.
// Caller holds l.mu.
func (l *Log) at(t time.Time) float64 {
	s := l.samples
	i := sort.Search(len(s), func(i int) bool { return !s[i].T.Before(t) })
	switch {
	case i == 0:
		return s[0].KWh
	case i == len(s):
		return s[len(s)-1].KWh
	}
	a, b := s[i-1], s[i]
	f := float64(t.Sub(a.T)) / float64(b.T.Sub(a.T))
	return a.KWh + f*(b.KWh-a.KWh)
}

// Hour is the usage of one clock hour.
type Hour struct {
	Start time.Time // local
	KWh   float64
	NT    bool
}

// Hours returns hourly usage in [from, to), hours in loc. Hours outside the
// recorded range have zero usage.
func (l *Log) Hours(from, to time.Time, loc *time.Location, t Tariff) []Hour {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.samples) == 0 {
		return nil
	}
	var out []Hour
	start := from.In(loc).Truncate(time.Hour) // zones with whole-hour offsets
	for h := start; h.Before(to); h = h.Add(time.Hour) {
		a, b := maxTime(h, from), minTime(h.Add(time.Hour), to)
		out = append(out, Hour{Start: h, KWh: l.at(b) - l.at(a), NT: t.IsNT(h)})
	}
	return out
}

// Usage sums VT and NT usage in [from, to).
func (l *Log) Usage(from, to time.Time, loc *time.Location, t Tariff) (vt, nt float64) {
	for _, h := range l.Hours(from, to, loc, t) {
		if h.NT {
			nt += h.KWh
		} else {
			vt += h.KWh
		}
	}
	return vt, nt
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
