// Package temps records temperature sensors and gives daily averages.
//
// The log is an append-only CSV with two kinds of lines:
//
//	1796159320,Улица,-4.8     a sample: unix seconds, sensor label, °C
//	2026-12-01,Улица,-4.9     a daily average entered by hand
//
// A day's average is the mean of its samples; a hand-entered value for the
// day wins (the last one if there are several).
package temps

import (
	"bufio"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const dateLayout = "2006-01-02"

type sample struct {
	t time.Time
	c float64
}

// Log is safe for concurrent use.
type Log struct {
	path    string
	mu      sync.Mutex
	samples map[string][]sample           // by label, sorted by time
	manual  map[string]map[string]float64 // date -> label -> °C
}

// Open loads the log from path; a missing file means it is empty.
func Open(path string) (*Log, error) {
	l := &Log{path: path, samples: map[string][]sample{}, manual: map[string]map[string]float64{}}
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
		parts := strings.Split(line, ",")
		if len(parts) != 3 {
			return nil, fmt.Errorf("%s:%d: bad line", path, n)
		}
		c, err := strconv.ParseFloat(parts[2], 64)
		if err != nil {
			return nil, fmt.Errorf("%s:%d: bad value", path, n)
		}
		if sec, err := strconv.ParseInt(parts[0], 10, 64); err == nil {
			l.samples[parts[1]] = append(l.samples[parts[1]], sample{time.Unix(sec, 0), c})
			continue
		}
		if _, err := time.Parse(dateLayout, parts[0]); err != nil {
			return nil, fmt.Errorf("%s:%d: bad time", path, n)
		}
		l.setManual(parts[0], parts[1], c)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	for _, s := range l.samples {
		sort.Slice(s, func(i, j int) bool { return s[i].t.Before(s[j].t) })
	}
	return l, nil
}

func (l *Log) setManual(date, label string, c float64) {
	if l.manual[date] == nil {
		l.manual[date] = map[string]float64{}
	}
	l.manual[date][label] = c
}

func (l *Log) appendLine(line string) error {
	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = fmt.Fprintln(f, line)
	return err
}

func checkLabel(label string) error {
	if label == "" || strings.ContainsAny(label, ",\n") {
		return fmt.Errorf("bad sensor label %q", label)
	}
	return nil
}

// Add records a sample.
func (l *Log) Add(t time.Time, label string, c float64) error {
	if err := checkLabel(label); err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.appendLine(fmt.Sprintf("%d,%s,%.2f", t.Unix(), label, c)); err != nil {
		return err
	}
	s := append(l.samples[label], sample{t, c})
	if n := len(s); n > 1 && s[n-1].t.Before(s[n-2].t) {
		sort.Slice(s, func(i, j int) bool { return s[i].t.Before(s[j].t) })
	}
	l.samples[label] = s
	return nil
}

// SetDay stores a daily average entered by hand; day is any time of that
// day in loc.
func (l *Log) SetDay(day time.Time, loc *time.Location, label string, c float64) error {
	if err := checkLabel(label); err != nil {
		return err
	}
	date := day.In(loc).Format(dateLayout)
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.appendLine(fmt.Sprintf("%s,%s,%.2f", date, label, c)); err != nil {
		return err
	}
	l.setManual(date, label, c)
	return nil
}

// mean of label's samples in [from, to). Caller holds l.mu.
func (l *Log) mean(label string, from, to time.Time) (float64, bool) {
	s := l.samples[label]
	i := sort.Search(len(s), func(i int) bool { return !s[i].t.Before(from) })
	var sum float64
	var n int
	for ; i < len(s) && s[i].t.Before(to); i++ {
		sum += s[i].c
		n++
	}
	if n == 0 {
		return 0, false
	}
	return sum / float64(n), true
}

// Day is one local day's averages.
type Day struct {
	Start time.Time          // local midnight
	Avg   map[string]float64 // by label; missing = no data
}

// Days returns the daily averages of every local day overlapping [from, to).
// A partial day (today) averages the samples within the range.
func (l *Log) Days(from, to time.Time, loc *time.Location, labels []string) []Day {
	l.mu.Lock()
	defer l.mu.Unlock()
	f := from.In(loc)
	var out []Day
	for d := time.Date(f.Year(), f.Month(), f.Day(), 0, 0, 0, 0, loc); d.Before(to); d = d.AddDate(0, 0, 1) {
		next := d.AddDate(0, 0, 1)
		day := Day{Start: d, Avg: map[string]float64{}}
		manual := l.manual[d.Format(dateLayout)]
		for _, label := range labels {
			if c, ok := manual[label]; ok {
				day.Avg[label] = c
			} else if c, ok := l.mean(label, maxTime(d, from), minTime(next, to)); ok {
				day.Avg[label] = c
			}
		}
		out = append(out, day)
	}
	return out
}

// Average is the mean of the daily averages in [from, to), per label; days
// without data are skipped.
func Average(days []Day, label string) (float64, bool) {
	var sum float64
	var n int
	for _, d := range days {
		if c, ok := d.Avg[label]; ok {
			sum += c
			n++
		}
	}
	if n == 0 {
		return 0, false
	}
	return math.Round(sum/float64(n)*10) / 10, true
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
