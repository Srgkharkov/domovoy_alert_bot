// Command domovoy runs the Telegram bot that controls an Aqara smart home.
//
// Usage:
//
//	domovoy                         run the bot
//	domovoy auth request            send an Aqara authorization code to AQARA_ACCOUNT
//	domovoy auth exchange <code>    exchange the code for tokens (saved to DATA_DIR)
//	domovoy check                   list homes, scenes and devices visible to the bot
//	domovoy read <did> <res>...     read device attribute values, e.g. 3.1.85
//	domovoy ewelink auth            print the eWeLink sign-in link (token is saved by the bot)
//	domovoy ewelink exchange <code> <region>  exchange an OAuth code manually
//	domovoy version                 print version
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/srgkharkov/domovoy_alert_bot/internal/alert"
	"github.com/srgkharkov/domovoy_alert_bot/internal/aqara"
	"github.com/srgkharkov/domovoy_alert_bot/internal/bot"
	"github.com/srgkharkov/domovoy_alert_bot/internal/config"
	"github.com/srgkharkov/domovoy_alert_bot/internal/connectlife"
	"github.com/srgkharkov/domovoy_alert_bot/internal/energy"
	"github.com/srgkharkov/domovoy_alert_bot/internal/esp"
	"github.com/srgkharkov/domovoy_alert_bot/internal/ewelink"
	homepkg "github.com/srgkharkov/domovoy_alert_bot/internal/home"
	"github.com/srgkharkov/domovoy_alert_bot/internal/schedule"
	"github.com/srgkharkov/domovoy_alert_bot/internal/temps"
	"github.com/srgkharkov/domovoy_alert_bot/internal/tuya"
	"github.com/srgkharkov/domovoy_alert_bot/internal/weather"

	// Time zone data built in: scenarios use home time zones even if the
	// image has no zoneinfo.
	_ "time/tzdata"
)

// version is set at build time: -ldflags "-X main.version=..."
var version = "dev"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := newLogger(cfg.LogLevel)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	store := aqara.NewFileTokenStore(filepath.Join(cfg.DataDir, "aqara_token.json"))
	home := aqara.NewClient(aqara.Options{
		APIURL: cfg.Aqara.APIURL,
		AppID:  cfg.Aqara.AppID,
		AppKey: cfg.Aqara.AppKey,
		KeyID:  cfg.Aqara.KeyID,
	}, store)

	if len(args) > 0 {
		switch args[0] {
		case "version":
			fmt.Println(version)
			return nil
		case "auth":
			if err := cfg.ValidateAqara(); err != nil {
				return err
			}
			return runAuth(ctx, home, cfg.Aqara.Account, args[1:])
		case "read":
			if len(args) < 3 {
				return fmt.Errorf("usage: domovoy read <did> <resourceId>...")
			}
			return runRead(ctx, home, args[1], args[2:])
		case "ewelink":
			if !cfg.EWeLink.Enabled() {
				return fmt.Errorf("EWELINK_APP_ID is not set")
			}
			return runEWeLink(ctx, newEWeLinkClient(cfg), args[1:])
		case "check":
			if err := cfg.ValidateAqara(); err != nil {
				return err
			}
			if err := runCheck(ctx, home); err != nil {
				return err
			}
			if cfg.Tuya.Enabled() {
				if err := runCheckTuya(ctx, cfg.Tuya, log); err != nil {
					return err
				}
			}
			// One cloud failing must not hide the others.
			if cfg.EWeLink.Enabled() {
				if err := runCheckEWeLink(ctx, newEWeLinkClient(cfg)); err != nil {
					fmt.Println("\neWeLink: ошибка:", err)
				}
			}
			if cfg.ConnectLife.Enabled() {
				if err := runCheckConnectLife(ctx, connectlife.NewClient(cfg.ConnectLife.Username, cfg.ConnectLife.Password)); err != nil {
					fmt.Println("\nConnectLife: ошибка:", err)
				}
			}
			if cfg.ESP.Enabled() {
				if err := runCheckESP(cfg.ESP, filepath.Join(cfg.DataDir, "esp_devices.json")); err != nil {
					fmt.Println("\nESP32: ошибка:", err)
				}
			}
			return nil
		default:
			return fmt.Errorf("unknown command %q", args[0])
		}
	}

	if err := cfg.ValidateBot(); err != nil {
		return err
	}
	homes := []homepkg.Home{homepkg.NewAqara(cfg.Aqara.HomeName, home)}
	if cfg.Tuya.Enabled() {
		homes = append(homes, tuyaHomes(ctx, cfg.Tuya, log)...)
	}
	if cfg.EWeLink.Enabled() {
		homes = withEWeLink(ctx, homes, newEWeLinkClient(cfg), cfg.EWeLink, log)
	}
	if cfg.ConnectLife.Enabled() {
		cl := connectlife.NewClient(cfg.ConnectLife.Username, cfg.ConnectLife.Password)
		homes = mergeHome(homes, cfg.ConnectLife.HomeID, homepkg.NewConnectLife(cl, "connectlife", "ConnectLife"), log)
	}
	var espHub *esp.Hub
	if cfg.ESP.Enabled() {
		tokens := make(map[string]string, len(cfg.ESP.Homes))
		for _, eh := range cfg.ESP.Homes {
			tokens[eh.ID] = eh.Token
		}
		espHub, err = esp.NewHub(esp.Options{
			Tokens:    tokens,
			StorePath: filepath.Join(cfg.DataDir, "esp_devices.json"),
			Log:       log,
		})
		if err != nil {
			return fmt.Errorf("esp hub: %w", err)
		}
		defer espHub.Close()
		for _, eh := range cfg.ESP.Homes {
			part := homepkg.NewESP(espHub, eh.ID, eh.Name)
			if merged, ok := homepkg.Merge(homes, eh.ID, part); ok {
				homes = merged
			} else {
				homes = append(homes, part)
			}
		}
	}
	b, err := bot.New(ctx, bot.Options{
		Token:          cfg.Telegram.Token,
		Aqara:          home,
		Homes:          homes,
		AllowedChatIDs: cfg.Telegram.AllowedChatIDs,
		Log:            log,
	})
	if err != nil {
		return fmt.Errorf("telegram: %w", err)
	}
	if err := enableSchedule(b, cfg, log); err != nil {
		return err
	}
	enableEnergy(ctx, b, cfg, homes, log)
	if cfg.Telegram.AdminChatID != 0 {
		access, err := bot.OpenAccessStore(filepath.Join(cfg.DataDir, "access.json"))
		if err != nil {
			return fmt.Errorf("access store: %w", err)
		}
		b.EnableAccessRequests(cfg.Telegram.AdminChatID, access)
	}

	watcher := alert.NewWatcher(home, b.Notifier(cfg.Alerts.ChatIDs), alert.DefaultRules, cfg.Alerts.PollInterval, log)
	go watcher.Run(ctx)

	extra := map[string]http.Handler{}
	if cfg.EWeLink.Enabled() {
		extra["/ewelink/oauth"] = ewelink.OAuthHandler(newEWeLinkClient(cfg), log)
	}
	if espHub != nil {
		extra["/esp/ws"] = espHub
	}
	if cfg.Alerts.PushSecret == "" {
		log.Warn("PUSH_SECRET not set: Aqara push disabled, alerts rely on polling", "interval", cfg.Alerts.PollInterval)
	}
	if cfg.Alerts.PushSecret != "" || len(extra) > 0 {
		go runPushServer(ctx, cfg.Alerts.PushListenAddr, cfg.Alerts.PushSecret, home, watcher, extra, log)
	}

	log.Info("domovoy started", "version", version, "alert_chats", len(cfg.Alerts.ChatIDs))
	return b.Run(ctx)
}

// enableEnergy starts recording the meter and turns on /energy and reports.
func enableEnergy(ctx context.Context, b *bot.Bot, cfg *config.Config, homes []homepkg.Home, log *slog.Logger) {
	e := cfg.Energy
	if e.Meter == "" {
		return
	}
	var h homepkg.Home
	for _, x := range homes {
		if x.ID() == e.HomeID {
			h = x
		}
	}
	if h == nil {
		log.Error("ENERGY_HOME not found, energy disabled", "home", e.HomeID)
		return
	}
	elog, err := energy.OpenLog(filepath.Join(cfg.DataDir, "energy-"+e.HomeID+".csv"))
	if err != nil {
		log.Error("energy log, energy disabled", "err", err)
		return
	}
	loc := time.Local
	if name, ok := cfg.HomeTimezones[e.HomeID]; ok {
		if l, err := time.LoadLocation(name); err == nil {
			loc = l
		}
	}
	tariff := energy.EPS
	tariff.BillingPowerKW = e.BillingPowerKW

	// Thermometers of the same home are logged from the same reading.
	var tlog *temps.Log
	var labels []string
	if len(e.TempSensors) > 0 {
		if tlog, err = temps.Open(filepath.Join(cfg.DataDir, "temperature-"+e.HomeID+".csv")); err != nil {
			log.Error("temperature log, temperatures disabled", "err", err)
			tlog = nil
		}
		for _, s := range e.TempSensors {
			labels = append(labels, s.Label)
		}
	}
	recordTemps := func(rs []homepkg.Reading) {
		now := time.Now()
		for _, s := range e.TempSensors {
			for _, r := range rs {
				if r.Kind == homepkg.Temperature && r.Device == s.Device && r.Online {
					if err := tlog.Add(now, s.Label, r.Value); err != nil {
						log.Error("temperature log", "err", err)
					}
				}
			}
		}
	}

	read := func(ctx context.Context) (float64, error) {
		rs, err := h.Readings(ctx)
		if err != nil {
			return 0, err
		}
		if tlog != nil {
			recordTemps(rs)
		}
		for _, r := range rs {
			if r.Kind == homepkg.Energy && r.Device == e.Meter {
				return r.Value, nil
			}
		}
		return 0, fmt.Errorf("meter %q not found in %s", e.Meter, h.Name())
	}
	go energy.Collect(ctx, elog, 5*time.Minute, read, log)
	ecfg := bot.EnergyConfig{
		HomeID: e.HomeID, Log: elog, Tariff: tariff, Loc: loc,
		StatePath: filepath.Join(cfg.DataDir, "energy-report.json"),
	}
	if tlog != nil {
		ecfg.Temps, ecfg.TempLabels = tlog, labels
	}
	if e.Weather {
		wlog, err := weather.OpenLog(filepath.Join(cfg.DataDir, "weather-"+e.HomeID+".csv"))
		if err != nil {
			log.Error("weather log, weather disabled", "err", err)
		} else {
			go weather.Run(ctx, wlog, &weather.Client{Lat: e.WeatherLat, Lon: e.WeatherLon}, 3*time.Hour, log)
			ecfg.Weather = wlog
		}
	}
	b.EnableEnergy(ecfg)
	log.Info("energy metering enabled", "home", e.HomeID, "meter", e.Meter, "zone", loc, "thermometers", labels, "weather", ecfg.Weather != nil)
}

// enableSchedule loads scenarios and home time zones.
func enableSchedule(b *bot.Bot, cfg *config.Config, log *slog.Logger) error {
	store, err := schedule.Open(filepath.Join(cfg.DataDir, "scenarios.json"))
	if err != nil {
		return fmt.Errorf("scenarios: %w", err)
	}
	locs := map[string]*time.Location{}
	for homeID, name := range cfg.HomeTimezones {
		loc, err := time.LoadLocation(name)
		if err != nil {
			return fmt.Errorf("HOME_TIMEZONES %s=%s: %w", homeID, name, err)
		}
		locs[homeID] = loc
	}
	b.EnableSchedule(store, locs, time.Local)
	log.Info("schedule enabled", "scenarios", len(store.List("")), "zones", len(locs))
	return nil
}

// tuyaHomes builds Tuya homes; names come from the API, with a fallback so a
// Tuya outage at startup does not stop the bot.
func tuyaHomes(ctx context.Context, cfg config.Tuya, log *slog.Logger) []homepkg.Home {
	client := newTuyaClient(cfg)
	var out []homepkg.Home
	for _, id := range cfg.HomeIDs {
		name := fmt.Sprintf("Tuya %d", id)
		reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		h, err := client.Home(reqCtx, id)
		cancel()
		if err != nil {
			log.Warn("tuya home name", "home", id, "err", err)
		} else {
			name = h.Name
		}
		out = append(out, homepkg.NewTuya(client, id, name))
	}
	return out
}

func newEWeLinkClient(cfg *config.Config) *ewelink.Client {
	return ewelink.NewClient(ewelink.Options{
		APIURL:      cfg.EWeLink.APIURL,
		AppID:       cfg.EWeLink.AppID,
		AppSecret:   cfg.EWeLink.AppSecret,
		RedirectURL: cfg.EWeLink.RedirectURL,
	}, filepath.Join(cfg.DataDir, "ewelink_token.json"))
}

// withEWeLink adds eWeLink devices: merged into the home EWELINK_HOME
// (one house, two clouds) or as a separate home.
func withEWeLink(ctx context.Context, homes []homepkg.Home, c *ewelink.Client, cfg config.EWeLink, log *slog.Logger) []homepkg.Home {
	familyID, name := "", "eWeLink"
	if cfg.Family != "" {
		name = cfg.Family
		reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		families, err := c.Families(reqCtx)
		cancel()
		if err != nil {
			// Without the family ID we would show devices of every home: skip.
			log.Error("ewelink families, eWeLink disabled until restart", "err", err)
			return homes
		}
		for _, f := range families {
			if f.Name == cfg.Family {
				familyID = f.ID
			}
		}
		if familyID == "" {
			log.Error("ewelink family not found, eWeLink disabled", "family", cfg.Family)
			return homes
		}
	}
	return mergeHome(homes, cfg.HomeID, homepkg.NewEWeLink(c, "ewelink", name, familyID), log)
}

// mergeHome adds part to the home homeID, or as a separate home if homeID
// is empty or unknown.
func mergeHome(homes []homepkg.Home, homeID string, part homepkg.Home, log *slog.Logger) []homepkg.Home {
	if homeID == "" {
		return append(homes, part)
	}
	merged, ok := homepkg.Merge(homes, homeID, part)
	if !ok {
		log.Error("home to merge into not found, added separately", "home", homeID, "part", part.ID())
		return append(homes, part)
	}
	return merged
}

func runEWeLink(ctx context.Context, c *ewelink.Client, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: domovoy ewelink auth | domovoy ewelink exchange <code> <region>")
	}
	switch args[0] {
	case "auth":
		fmt.Println("Откройте ссылку и войдите в аккаунт eWeLink.")
		fmt.Println("После входа eWeLink вернёт вас на сайт бота, и бот сохранит токен:")
		fmt.Println()
		fmt.Println(c.AuthURL())
		return nil
	case "exchange":
		if len(args) < 3 {
			return fmt.Errorf("usage: domovoy ewelink exchange <code> <region>")
		}
		t, err := c.Exchange(ctx, args[1], args[2])
		if err != nil {
			return err
		}
		fmt.Printf("Готово. Токен сохранён, действует до %s.\n", t.ExpiresAt.Format("2006-01-02"))
		return nil
	default:
		return fmt.Errorf("unknown ewelink subcommand %q", args[0])
	}
}

// runCheckEWeLink prints eWeLink homes and devices with their raw params.
func runCheckEWeLink(ctx context.Context, c *ewelink.Client) error {
	families, err := c.Families(ctx)
	if err != nil {
		return err
	}
	names := map[string]string{}
	for _, f := range families {
		names[f.ID] = f.Name
	}
	devices, err := c.Devices(ctx, "")
	if err != nil {
		return err
	}
	fmt.Printf("\neWeLink: домов %d, устройств %d\n", len(families), len(devices))
	for _, d := range devices {
		status := "🟢"
		if !d.Online {
			status = "🔴"
		}
		fmt.Printf("  %s %-30s %-20s дом «%s»\n", status, d.Name, d.Brand+" "+d.Model, names[d.FamilyID])
		for k, v := range d.Params {
			switch k {
			case "switch", "switches", "power", "voltage", "current", "temperature", "humidity",
				"currentTemperature", "currentHumidity", "battery":
				fmt.Printf("       %s = %v\n", k, v)
			}
		}
	}
	return nil
}

// runCheckConnectLife prints ConnectLife appliances and key properties.
func runCheckConnectLife(ctx context.Context, c *connectlife.Client) error {
	list, err := c.Appliances(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("\nConnectLife: устройств %d\n", len(list))
	for _, a := range list {
		status := "🟢"
		if !a.Online() {
			status = "🔴"
		}
		fmt.Printf("  %s %-30s тип %s  %s\n", status, a.Name, a.TypeCode, a.FeatureName)
		for _, k := range []string{"t_power", "t_temp", "f_temp_in", "t_work_mode", "t_fan_speed"} {
			if v, ok := a.Status[k]; ok {
				fmt.Printf("       %s = %s\n", k, v)
			}
		}
	}
	return nil
}

// runCheckESP prints configured ESP32 homes and their persisted devices.
func runCheckESP(cfg config.ESP, storePath string) error {
	tokens := make(map[string]string, len(cfg.Homes))
	for _, h := range cfg.Homes {
		tokens[h.ID] = h.Token
	}
	hub, err := esp.NewHub(esp.Options{Tokens: tokens, StorePath: storePath})
	if err != nil {
		return err
	}
	for _, h := range cfg.Homes {
		devs := hub.Devices(h.ID)
		fmt.Printf("\nESP32: 🏠 %s  [%s], устройств %d\n", h.Name, h.ID, len(devs))
		for _, d := range devs {
			fmt.Printf("  • %-28s %-26s %s\n", d.Name, d.Model, d.ID)
		}
	}
	return nil
}

func newTuyaClient(cfg config.Tuya) *tuya.Client {
	return tuya.NewClient(tuya.Options{BaseURL: cfg.APIURL, AccessID: cfg.AccessID, Secret: cfg.Secret})
}

// runPushServer serves Aqara Message Push callbacks, eWeLink OAuth redirects
// and the ESP32 WebSocket hub. TLS is terminated by Caddy in front of the container.
func runPushServer(ctx context.Context, addr, secret string, home *aqara.Client, w *alert.Watcher, extra map[string]http.Handler, log *slog.Logger) {
	mux := http.NewServeMux()
	for path, h := range extra {
		mux.Handle(path, h)
	}
	if secret != "" {
		mux.Handle("/aqara/push/"+secret, aqara.PushHandler(home, w.HandleReports, log))
	}
	mux.HandleFunc("/healthz", func(rw http.ResponseWriter, _ *http.Request) {
		_, _ = rw.Write([]byte("ok"))
	})

	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	log.Info("http server listening", "addr", addr, "aqara_push", secret != "", "extra_routes", len(extra))
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("push server stopped", "err", err)
	}
}

func runAuth(ctx context.Context, c *aqara.Client, account string, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: domovoy auth request | domovoy auth exchange <code>")
	}
	switch args[0] {
	case "request":
		if err := c.RequestAuthCode(ctx, account, "1y"); err != nil {
			return err
		}
		fmt.Printf("Код авторизации отправлен на %s.\nДальше: domovoy auth exchange <code>\n", account)
		return nil
	case "exchange":
		if len(args) < 2 {
			return fmt.Errorf("usage: domovoy auth exchange <code>")
		}
		tok, err := c.ExchangeAuthCode(ctx, account, args[1])
		if err != nil {
			return err
		}
		fmt.Printf("Готово. Токен сохранён, действует до %s.\n", tok.ExpiresAt.Format("2006-01-02"))
		return nil
	default:
		return fmt.Errorf("unknown auth subcommand %q", args[0])
	}
}

// runRead prints current values of device attributes with their timestamps.
func runRead(ctx context.Context, c *aqara.Client, did string, resourceIDs []string) error {
	vals, err := c.ReadResources(ctx, []aqara.ResourceQuery{{SubjectID: did, ResourceIDs: resourceIDs}})
	if err != nil {
		return err
	}
	for _, v := range vals {
		fmt.Printf("%-10s = %-8s (%s)\n", v.ResourceID, v.Value, time.UnixMilli(v.TimeStamp).Format("2006-01-02 15:04:05"))
	}
	return nil
}

// runCheck prints what the authorized Aqara account can see. Useful after setup.
func runCheck(ctx context.Context, c *aqara.Client) error {
	positions, err := c.ListPositions(ctx, "")
	if err != nil {
		return err
	}
	fmt.Printf("Дома (%d):\n", len(positions))
	for _, p := range positions {
		fmt.Printf("  🏠 %s  [%s]\n", p.PositionName, p.PositionID)
		scenes, err := c.ListScenes(ctx, p.PositionID)
		if err != nil {
			fmt.Printf("     сценарии: ошибка: %v\n", err)
			continue
		}
		for _, s := range scenes {
			fmt.Printf("     ▶️  %s  [%s]\n", s.Name, s.SceneID)
		}
	}

	devices, err := c.ListDevices(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("\nУстройства (%d):\n", len(devices))
	for _, d := range devices {
		status := "🟢"
		if !d.Online() {
			status = "🔴"
		}
		fmt.Printf("  %s %-30s %-28s %s\n", status, d.DeviceName, d.Model, d.DID)
	}
	return nil
}

// runCheckTuya prints Tuya homes with devices and current readings.
func runCheckTuya(ctx context.Context, cfg config.Tuya, log *slog.Logger) error {
	for _, h := range tuyaHomes(ctx, cfg, log) {
		fmt.Printf("\nTuya: 🏠 %s  [%s]\n", h.Name(), h.ID())
		devices, err := h.Devices(ctx)
		if err != nil {
			return err
		}
		for _, d := range devices {
			status := "🟢"
			if !d.Online {
				status = "🔴"
			}
			fmt.Printf("  %s %-30s %s\n", status, d.Name, d.Model)
		}
		readings, err := h.Readings(ctx)
		if err != nil {
			return err
		}
		kinds := map[homepkg.Kind]string{
			homepkg.Temperature: "°C", homepkg.Humidity: "% RH", homepkg.Battery: "% battery",
			homepkg.Power: "W", homepkg.Energy: "kWh total",
		}
		for _, r := range readings {
			fmt.Printf("     %-28s %10.2f %s\n", r.Device, r.Value, kinds[r.Kind])
		}
	}
	return nil
}

func newLogger(level string) *slog.Logger {
	var l slog.Level
	switch strings.ToLower(level) {
	case "debug":
		l = slog.LevelDebug
	case "warn":
		l = slog.LevelWarn
	case "error":
		l = slog.LevelError
	default:
		l = slog.LevelInfo
	}
	return slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: l}))
}
