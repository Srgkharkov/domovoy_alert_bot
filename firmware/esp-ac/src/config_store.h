#pragma once

#include <Arduino.h>

struct DeviceConfig {
  String ssid;
  String pass;
  String server_url;  // e.g. wss://bot.example.com/esp/ws
  String token;       // Home Bearer token from ESP_HOMES
  String device_name; // Display name in Telegram, e.g. "Кондиционер зал"
  String protocol;    // "auto" | "hon" | "smartair2"
  int tx_power_dbm;   // Wi-Fi TX power (8, 11, 15, 19) for SuperMini antenna stability

  bool is_configured() const {
    return !ssid.isEmpty() && !server_url.isEmpty() && !token.isEmpty() && !device_name.isEmpty();
  }
};

struct ParsedURL {
  bool valid = false;
  bool tls = true;
  String host;
  uint16_t port = 443;
  String path = "/esp/ws";
};

namespace config_store {

void load(DeviceConfig &cfg);
bool save(const DeviceConfig &cfg);
void clear();

// Stable hardware-derived device ID based on factory eFuse MAC: "ac-aabbccddeeff".
String device_id();

// Short AP name for captive portal: "Domovoy-AC-EEFF".
String ap_ssid();

// Parses ws:// or wss:// URLs into host, port, path, tls.
ParsedURL parse_ws_url(const String &url);

} // namespace config_store
