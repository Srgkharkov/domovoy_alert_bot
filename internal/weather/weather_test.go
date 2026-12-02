package weather

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSyncAndDays(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Belgrade")
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, loc)
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		// 48 hours from 1 Dec 00:00: temp -h/2 on day 1, +1 on day 2; the last hour has no data yet.
		var ts, temp, other string
		for i := 0; i < 48; i++ {
			sep := ","
			if i == 0 {
				sep = ""
			}
			v := fmt.Sprint(-float64(i) / 2)
			if i >= 24 {
				v = "1"
			}
			if i == 47 {
				v = "null"
			}
			ts += sep + fmt.Sprint(start.Add(time.Duration(i)*time.Hour).Unix())
			temp += sep + v
			other += sep + "500"
		}
		fmt.Fprintf(w, `{"hourly":{"time":[%s],"temperature_2m":[%s],"relative_humidity_2m":[%s],"wind_speed_10m":[%s],"shortwave_radiation":[%s],"cloud_cover":[%s]}}`,
			ts, temp, other, other, other, other)
	}))
	defer srv.Close()

	path := filepath.Join(t.TempDir(), "w.csv")
	l, _ := OpenLog(path)
	c := &Client{Lat: 1, Lon: 2, BaseURL: srv.URL}
	now := start.Add(47*time.Hour + 30*time.Minute) // 2 Dec 23:30
	n, err := Sync(context.Background(), l, c, 2, now)
	if err != nil || n != 47 {
		t.Fatalf("sync: %d, %v", n, err)
	}
	if query == "" || !strings.Contains(query, "wind_speed_unit=ms") || !strings.Contains(query, "past_days=2") {
		t.Errorf("query = %s", query)
	}
	if n, _ := Sync(context.Background(), l, c, 2, now); n != 0 {
		t.Errorf("second sync added %d", n)
	}

	l2, err := OpenLog(path)
	if err != nil {
		t.Fatal(err)
	}
	days := l2.Days(start, start.AddDate(0, 0, 2), loc)
	if len(days) != 2 || days[0].Hours != 24 || days[1].Hours != 23 {
		t.Fatalf("days = %+v", days)
	}
	d := days[0]
	if math.Abs(d.Temp-(-5.75)) > 0.051 || d.TempMin != -11.5 || d.TempMax != 0 || d.Wind != 500 || math.Abs(d.Sun-12) > 1e-9 {
		t.Errorf("day 1 = %+v", d)
	}
	if days[1].Temp != 1 {
		t.Errorf("day 2 = %+v", days[1])
	}
}
