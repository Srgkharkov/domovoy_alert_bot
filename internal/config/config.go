// Package config loads application settings from environment variables.
//
// Secrets are never stored in code: locally they live in a .env file
// (git-ignored), in Docker they are passed via `env_file` in docker-compose.
package config

import (
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config is the full application configuration.
type Config struct {
	Telegram    Telegram
	Aqara       Aqara
	Tuya        Tuya
	EWeLink     EWeLink
	ConnectLife ConnectLife
	ESP         ESP
	Alerts      Alerts
	DataDir     string // directory for persistent state (Aqara tokens)
	// HomeTimezones: home ID -> IANA zone for scenarios (HOME_TIMEZONES);
	// other homes use the process time zone (TZ).
	HomeTimezones map[string]string
	Energy        Energy
	LogLevel      string // debug | info | warn | error
}

// Alerts configures sensor notifications.
type Alerts struct {
	ChatIDs      []int64       // where to send alerts; default = Telegram.AllowedChatIDs
	PollInterval time.Duration // fallback polling of leak sensors
	// HTTP receiver for Aqara Message Push. Disabled if PushSecret is empty.
	PushListenAddr string // e.g. ":8080"
	PushSecret     string // random path segment: /aqara/push/<secret>
}

// Telegram holds Telegram Bot API settings.
type Telegram struct {
	Token          string
	AllowedChatIDs []int64 // only these chats may control the bot
	// AdminChatID receives access requests from unknown chats (0 = disabled).
	AdminChatID int64
}

// Aqara holds Aqara Open API (developer.aqara.com) settings.
type Aqara struct {
	APIURL  string // regional endpoint, e.g. https://open-ger.aqara.com
	AppID   string
	AppKey  string
	KeyID   string
	Account string // Aqara Home account (email / phone) used for authorization
	// HomeName is how the bot calls the Aqara home in chats.
	HomeName string
}

// Tuya holds Tuya Cloud (platform.tuya.com) settings. Disabled if AccessID is empty.
type Tuya struct {
	APIURL   string // regional endpoint, e.g. https://openapi.tuyaeu.com
	AccessID string
	Secret   string
	HomeIDs  []int64 // Tuya app homes the bot manages
}

// EWeLink holds eWeLink (dev.ewelink.cc) OAuth app settings. Disabled if AppID is empty.
type EWeLink struct {
	APIURL      string // e.g. https://eu-apia.coolkit.cc
	AppID       string
	AppSecret   string
	RedirectURL string // https://<PUBLIC_DOMAIN>/ewelink/oauth
	// Family is the eWeLink home whose devices the bot uses ("" = all).
	Family string
	// HomeID merges eWeLink devices into an existing home (e.g. "tuya-123");
	// empty = a separate home named after Family.
	HomeID string
}

// Energy configures electricity metering (ENERGY_*). Disabled if Meter is empty.
type Energy struct {
	HomeID         string  // home with the meter, e.g. "tuya-123"
	Meter          string  // device name of the meter in that home
	BillingPowerKW float64 // "обрачунска снага" from the bill
	// TempSensors are thermometers of the same home logged with the meter
	// (TEMP_SENSORS="Улица=датчик на улице,Кухня=кухня"), in display order.
	TempSensors []TempSensor
	// Weather at the home from Open-Meteo (WEATHER_LAT, WEATHER_LON); off unless both are set.
	Weather                bool
	WeatherLat, WeatherLon float64
}

// TempSensor maps a display label to a device name.
type TempSensor struct {
	Label  string
	Device string
}

// parseTempSensors parses "Label=device,..." keeping the order.
func parseTempSensors(s string) ([]TempSensor, error) {
	var out []TempSensor
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if !ok || k == "" || v == "" {
			return nil, fmt.Errorf("expected label=device, got %q", part)
		}
		out = append(out, TempSensor{Label: k, Device: v})
	}
	return out, nil
}

// ConnectLife holds Hisense ConnectLife account settings. Disabled if Username is empty.
type ConnectLife struct {
	Username string
	Password string
	HomeID   string // merge appliances into this home (e.g. "tuya-123"); empty = separate home
}

// ESPHome configures one home backed by local ESP32 devices connecting over WebSocket.
type ESPHome struct {
	ID    string // stable home ID (e.g. "dacha", or an existing home ID to merge into)
	Name  string // display name shown in Telegram
	Token string // shared Bearer token authorizing ESP32 boards into this home
}

// ESP holds settings for ESP32 WebSocket homes (ESP_HOMES).
type ESP struct {
	Homes []ESPHome
}

// Enabled reports whether any ESP32 homes are configured.
func (e ESP) Enabled() bool { return len(e.Homes) > 0 }

// Enabled reports whether ConnectLife is configured.
func (c ConnectLife) Enabled() bool { return c.Username != "" }

// Enabled reports whether eWeLink is configured.
func (e EWeLink) Enabled() bool { return e.AppID != "" }

// Enabled reports whether Tuya is configured.
func (t Tuya) Enabled() bool { return t.AccessID != "" }

// Load reads configuration from the environment.
func Load() (*Config, error) {
	chatIDs, err := parseInt64List(os.Getenv("TELEGRAM_ALLOWED_CHAT_IDS"))
	if err != nil {
		return nil, fmt.Errorf("TELEGRAM_ALLOWED_CHAT_IDS: %w", err)
	}

	var adminID int64
	if v := strings.TrimSpace(os.Getenv("TELEGRAM_ADMIN_CHAT_ID")); v != "" {
		if adminID, err = strconv.ParseInt(v, 10, 64); err != nil {
			return nil, fmt.Errorf("TELEGRAM_ADMIN_CHAT_ID: %w", err)
		}
	}

	alertChats, err := parseInt64List(os.Getenv("TELEGRAM_ALERT_CHAT_IDS"))
	if err != nil {
		return nil, fmt.Errorf("TELEGRAM_ALERT_CHAT_IDS: %w", err)
	}
	if len(alertChats) == 0 {
		alertChats = chatIDs
	}
	poll, err := time.ParseDuration(getenv("ALERT_POLL_INTERVAL", "5m"))
	if err != nil {
		return nil, fmt.Errorf("ALERT_POLL_INTERVAL: %w", err)
	}

	tuyaHomes, err := parseInt64List(os.Getenv("TUYA_HOME_IDS"))
	if err != nil {
		return nil, fmt.Errorf("TUYA_HOME_IDS: %w", err)
	}

	var billingPower float64
	if v := strings.TrimSpace(os.Getenv("ENERGY_BILLING_POWER_KW")); v != "" {
		if billingPower, err = strconv.ParseFloat(strings.Replace(v, ",", ".", 1), 64); err != nil {
			return nil, fmt.Errorf("ENERGY_BILLING_POWER_KW: %w", err)
		}
	}

	var weatherLat, weatherLon float64
	latS, lonS := strings.TrimSpace(os.Getenv("WEATHER_LAT")), strings.TrimSpace(os.Getenv("WEATHER_LON"))
	weather := latS != "" || lonS != ""
	if weather {
		var err1, err2 error
		weatherLat, err1 = strconv.ParseFloat(latS, 64)
		weatherLon, err2 = strconv.ParseFloat(lonS, 64)
		if err1 != nil || err2 != nil || math.Abs(weatherLat) > 90 || math.Abs(weatherLon) > 180 {
			return nil, fmt.Errorf("WEATHER_LAT/WEATHER_LON: need both, in degrees, e.g. 45.25 and 19.84")
		}
	}

	tempSensors, err := parseTempSensors(os.Getenv("TEMP_SENSORS"))
	if err != nil {
		return nil, fmt.Errorf("TEMP_SENSORS: %w", err)
	}

	homeTZ, err := parsePairs(os.Getenv("HOME_TIMEZONES"))
	if err != nil {
		return nil, fmt.Errorf("HOME_TIMEZONES: %w", err)
	}

	espHomes, err := parseESPHomes(os.Getenv("ESP_HOMES"))
	if err != nil {
		return nil, fmt.Errorf("ESP_HOMES: %w", err)
	}

	return &Config{
		Telegram: Telegram{
			Token:          os.Getenv("TELEGRAM_BOT_TOKEN"),
			AllowedChatIDs: chatIDs,
			AdminChatID:    adminID,
		},
		Aqara: Aqara{
			APIURL:   getenv("AQARA_API_URL", "https://open-ger.aqara.com"),
			AppID:    os.Getenv("AQARA_APP_ID"),
			AppKey:   os.Getenv("AQARA_APP_KEY"),
			KeyID:    os.Getenv("AQARA_KEY_ID"),
			Account:  os.Getenv("AQARA_ACCOUNT"),
			HomeName: getenv("AQARA_HOME_NAME", "Дом"),
		},
		Tuya: Tuya{
			APIURL:   getenv("TUYA_API_URL", "https://openapi.tuyaeu.com"),
			AccessID: os.Getenv("TUYA_ACCESS_ID"),
			Secret:   os.Getenv("TUYA_ACCESS_SECRET"),
			HomeIDs:  tuyaHomes,
		},
		EWeLink: EWeLink{
			APIURL:      getenv("EWELINK_API_URL", "https://eu-apia.coolkit.cc"),
			AppID:       os.Getenv("EWELINK_APP_ID"),
			AppSecret:   os.Getenv("EWELINK_APP_SECRET"),
			RedirectURL: os.Getenv("EWELINK_REDIRECT_URL"),
			Family:      os.Getenv("EWELINK_FAMILY"),
			HomeID:      os.Getenv("EWELINK_HOME"),
		},
		ConnectLife: ConnectLife{
			Username: os.Getenv("CONNECTLIFE_USERNAME"),
			Password: os.Getenv("CONNECTLIFE_PASSWORD"),
			HomeID:   os.Getenv("CONNECTLIFE_HOME"),
		},
		ESP: ESP{
			Homes: espHomes,
		},
		Alerts: Alerts{
			ChatIDs:        alertChats,
			PollInterval:   poll,
			PushListenAddr: getenv("PUSH_LISTEN_ADDR", ":8080"),
			PushSecret:     os.Getenv("PUSH_SECRET"),
		},
		DataDir:       getenv("DATA_DIR", "./data"),
		HomeTimezones: homeTZ,
		Energy: Energy{
			HomeID:         os.Getenv("ENERGY_HOME"),
			Meter:          os.Getenv("ENERGY_METER"),
			BillingPowerKW: billingPower,
			TempSensors:    tempSensors,
			Weather:        weather,
			WeatherLat:     weatherLat,
			WeatherLon:     weatherLon,
		},
		LogLevel: getenv("LOG_LEVEL", "info"),
	}, nil
}

// ValidateAqara checks that all Aqara credentials are present.
func (c *Config) ValidateAqara() error {
	var missing []string
	for name, v := range map[string]string{
		"AQARA_API_URL": c.Aqara.APIURL,
		"AQARA_APP_ID":  c.Aqara.AppID,
		"AQARA_APP_KEY": c.Aqara.AppKey,
		"AQARA_KEY_ID":  c.Aqara.KeyID,
		"AQARA_ACCOUNT": c.Aqara.Account,
	} {
		if v == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing required env: %s", strings.Join(missing, ", "))
	}
	return nil
}

// ValidateBot checks everything needed to run the Telegram bot.
func (c *Config) ValidateBot() error {
	if c.Telegram.Token == "" {
		return errors.New("missing required env: TELEGRAM_BOT_TOKEN")
	}
	if c.Tuya.Enabled() && (c.Tuya.Secret == "" || len(c.Tuya.HomeIDs) == 0) {
		return errors.New("TUYA_ACCESS_ID is set: TUYA_ACCESS_SECRET and TUYA_HOME_IDS are required too")
	}
	if c.EWeLink.Enabled() && (c.EWeLink.AppSecret == "" || c.EWeLink.RedirectURL == "") {
		return errors.New("EWELINK_APP_ID is set: EWELINK_APP_SECRET and EWELINK_REDIRECT_URL are required too")
	}
	return c.ValidateAqara()
}

func getenv(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

// parsePairs parses "a=x,b=y".
func parsePairs(s string) (map[string]string, error) {
	out := map[string]string{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		if !ok || strings.TrimSpace(k) == "" || strings.TrimSpace(v) == "" {
			return nil, fmt.Errorf("expected key=value, got %q", part)
		}
		out[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return out, nil
}

func parseInt64List(s string) ([]int64, error) {
	var out []int64
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		n, err := strconv.ParseInt(part, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid chat id %q: %w", part, err)
		}
		out = append(out, n)
	}
	return out, nil
}

// parseESPHomes parses "id:Name:token,..." for ESP_HOMES.
func parseESPHomes(s string) ([]ESPHome, error) {
	var out []ESPHome
	seenID := map[string]bool{}
	seenTok := map[string]bool{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		fields := strings.SplitN(part, ":", 3)
		if len(fields) != 3 {
			return nil, fmt.Errorf("expected id:name:token, got %q", part)
		}
		id := strings.TrimSpace(fields[0])
		name := strings.TrimSpace(fields[1])
		tok := strings.TrimSpace(fields[2])
		if id == "" || name == "" || tok == "" {
			return nil, fmt.Errorf("empty id, name or token in %q", part)
		}
		if strings.ContainsAny(id, "| ") {
			return nil, fmt.Errorf("invalid home id %q", id)
		}
		if seenID[id] {
			return nil, fmt.Errorf("duplicate home id %q", id)
		}
		if seenTok[tok] {
			return nil, fmt.Errorf("duplicate token for home %q", id)
		}
		seenID[id] = true
		seenTok[tok] = true
		out = append(out, ESPHome{ID: id, Name: name, Token: tok})
	}
	return out, nil
}
