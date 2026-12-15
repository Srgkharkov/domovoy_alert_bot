#include <Arduino.h>
#include <WiFi.h>

#include "config_store.h"
#include "haier_ac.h"
#include "pins.h"
#include "portal.h"
#include "reset_btn.h"
#include "status_led.h"
#include "ws_client.h"

namespace {

DeviceConfig g_cfg;
StatusLed g_led;
ResetButton g_reset;
Portal g_portal;
HaierAC g_ac;
BotWSClient g_ws;

bool g_setup_mode = false;
bool g_ws_started = false;
uint32_t g_last_wifi_attempt_ms = 0;

wifi_power_t map_tx_power(int dbm) {
  if (dbm <= 9)
    return WIFI_POWER_8_5dBm;
  if (dbm <= 12)
    return WIFI_POWER_11dBm;
  if (dbm <= 16)
    return WIFI_POWER_15dBm;
  return WIFI_POWER_19_5dBm;
}

void trigger_factory_reset() {
  Serial.println("[main] factory reset triggered -> wiping NVS");
  g_led.set_mode(LedMode::RESETTING);
  config_store::clear();
  g_led.flash_reset_ack();
  ESP.restart();
}

void connect_wifi() {
  g_last_wifi_attempt_ms = millis();
  Serial.printf("[wifi] connecting to '%s' (tx=%d dBm)...\n", g_cfg.ssid.c_str(), g_cfg.tx_power_dbm);
  WiFi.mode(WIFI_STA);
  WiFi.setAutoReconnect(true);
  WiFi.persistent(false);
  WiFi.begin(g_cfg.ssid.c_str(), g_cfg.pass.c_str());
  WiFi.setTxPower(map_tx_power(g_cfg.tx_power_dbm));
}

} // namespace

void setup() {
  Serial.begin(115200);
  delay(300);
  Serial.printf("\n=== Domovoy ESP-AC (%s) ===\n", config_store::device_id().c_str());

  g_led.begin();
  g_reset.begin();
  config_store::load(g_cfg);

  if (!g_cfg.is_configured()) {
    g_setup_mode = true;
    g_led.set_mode(LedMode::SETUP_AP);
    g_portal.begin_setup_ap(g_cfg);
    return;
  }

  g_led.set_mode(LedMode::CONNECTING);
  g_ac.begin(g_cfg.protocol);
  g_ac.set_state_callback([](const ACState &st) { g_ws.send_state(st); });

  connect_wifi();
  g_portal.begin_status_server(g_cfg, g_ac, g_ws);
}

void loop() {
  if (g_reset.poll()) {
    trigger_factory_reset();
  }

  if (g_setup_mode) {
    g_led.set_mode(g_reset.is_held() ? LedMode::RESETTING : LedMode::SETUP_AP);
    g_led.loop();
    g_portal.loop();
    return;
  }

  g_ac.loop();
  g_portal.loop();

  if (WiFi.status() == WL_CONNECTED) {
    if (!g_ws_started) {
      Serial.printf("[wifi] connected, IP=%s RSSI=%d\n", WiFi.localIP().toString().c_str(),
                    WiFi.RSSI());
      g_ws.begin(g_cfg, g_ac);
      g_ws_started = true;
    }
    g_ws.loop();
  } else {
    // Never fall back to AP on a temporary router/power outage: keep retrying STA.
    if (millis() - g_last_wifi_attempt_ms >= 15000) {
      connect_wifi();
    }
  }

  if (g_reset.is_held()) {
    g_led.set_mode(LedMode::RESETTING);
  } else if (WiFi.status() != WL_CONNECTED || !g_ws.is_connected()) {
    g_led.set_mode(LedMode::CONNECTING);
  } else if (!g_ac.is_online()) {
    g_led.set_mode(LedMode::ONLINE_NO_AC);
  } else {
    g_led.set_mode(LedMode::ONLINE_OK);
  }
  g_led.loop();
}
