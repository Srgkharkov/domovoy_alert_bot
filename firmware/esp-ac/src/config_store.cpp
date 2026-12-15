#include "config_store.h"

#include <Preferences.h>
#include <esp_mac.h>

namespace config_store {

static const char *kNamespace = "domovoy";

void load(DeviceConfig &cfg) {
  Preferences prefs;
  prefs.begin(kNamespace, true);
  cfg.ssid = prefs.getString("ssid", "");
  cfg.pass = prefs.getString("pass", "");
  cfg.server_url = prefs.getString("url", "");
  cfg.token = prefs.getString("token", "");
  cfg.device_name = prefs.getString("name", "Кондиционер");
  cfg.protocol = prefs.getString("proto", "auto");
  cfg.tx_power_dbm = prefs.getInt("txpwr", 11);
  prefs.end();

  if (cfg.protocol != "auto" && cfg.protocol != "hon" && cfg.protocol != "smartair2") {
    cfg.protocol = "auto";
  }
  if (cfg.tx_power_dbm < 8 || cfg.tx_power_dbm > 20) {
    cfg.tx_power_dbm = 11;
  }
}

bool save(const DeviceConfig &cfg) {
  Preferences prefs;
  if (!prefs.begin(kNamespace, false)) {
    return false;
  }
  prefs.putString("ssid", cfg.ssid);
  prefs.putString("pass", cfg.pass);
  prefs.putString("url", cfg.server_url);
  prefs.putString("token", cfg.token);
  prefs.putString("name", cfg.device_name);
  prefs.putString("proto", cfg.protocol);
  prefs.putInt("txpwr", cfg.tx_power_dbm);
  prefs.end();
  return true;
}

void clear() {
  Preferences prefs;
  if (prefs.begin(kNamespace, false)) {
    prefs.clear();
    prefs.end();
  }
}

static void read_mac(uint8_t mac[6]) {
  esp_read_mac(mac, ESP_MAC_WIFI_STA);
}

String device_id() {
  uint8_t mac[6] = {0};
  read_mac(mac);
  char buf[20];
  snprintf(buf, sizeof(buf), "ac-%02x%02x%02x%02x%02x%02x",
           mac[0], mac[1], mac[2], mac[3], mac[4], mac[5]);
  return String(buf);
}

String ap_ssid() {
  uint8_t mac[6] = {0};
  read_mac(mac);
  char buf[24];
  snprintf(buf, sizeof(buf), "Domovoy-AC-%02X%02X", mac[4], mac[5]);
  return String(buf);
}

ParsedURL parse_ws_url(const String &raw) {
  ParsedURL out;
  String s = raw;
  s.trim();
  if (s.startsWith("wss://")) {
    out.tls = true;
    out.port = 443;
    s = s.substring(6);
  } else if (s.startsWith("ws://")) {
    out.tls = false;
    out.port = 80;
    s = s.substring(5);
  } else {
    return out;
  }

  int slash = s.indexOf('/');
  String hostport = (slash >= 0) ? s.substring(0, slash) : s;
  out.path = (slash >= 0) ? s.substring(slash) : "/esp/ws";

  int colon = hostport.indexOf(':');
  if (colon >= 0) {
    out.host = hostport.substring(0, colon);
    int p = hostport.substring(colon + 1).toInt();
    if (p <= 0 || p > 65535) {
      return out;
    }
    out.port = static_cast<uint16_t>(p);
  } else {
    out.host = hostport;
  }
  out.valid = !out.host.isEmpty();
  return out;
}

} // namespace config_store
