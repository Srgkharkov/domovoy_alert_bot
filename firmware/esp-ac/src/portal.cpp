#include "portal.h"

#include <Update.h>
#include <WiFi.h>
#include <algorithm>

#ifndef FW_VERSION
#define FW_VERSION "dev"
#endif

namespace {

constexpr uint16_t kDnsPort = 53;

const char *kStyleCSS =
    "<style>"
    "body{font-family:-apple-system,BlinkMacSystemFont,sans-serif;max-width:480px;margin:20px auto;padding:0 16px;color:#1f2937;background:#f8fafc}"
    "h1{font-size:1.3rem;margin:0 0 12px}h2{font-size:1.05rem;margin:18px 0 8px}"
    ".card{background:#fff;border-radius:12px;padding:16px;box-shadow:0 1px 4px rgba(0,0,0,.08);margin-bottom:14px}"
    "label{display:block;font-size:.88rem;font-weight:600;margin:10px 0 4px}"
    "input,select{width:100%;box-sizing:border-box;padding:10px;border:1px solid #cbd5e1;border-radius:8px;font-size:.95rem}"
    "button,.btn{display:inline-block;width:100%;padding:11px;margin-top:14px;border:0;border-radius:8px;background:#2563eb;color:#fff;font-size:1rem;font-weight:600;cursor:pointer;text-align:center;text-decoration:none;box-sizing:border-box}"
    ".btn-sec{background:#475569;margin-top:8px}.net{display:flex;justify-content:space-between;padding:8px 10px;border:1px solid #e2e8f0;border-radius:8px;margin:6px 0;cursor:pointer;background:#f8fafc}"
    ".net:hover{background:#eff6ff;border-color:#93c5fd}.muted{color:#64748b;font-size:.82rem}"
    "code{background:#f1f5f9;padding:2px 5px;border-radius:4px;font-size:.85rem;word-break:break-all}"
    "table{width:100%;border-collapse:collapse;font-size:.9rem}td{padding:5px 0;border-bottom:1px solid #f1f5f9}td:last-child{text-align:right;font-weight:500}"
    "</style>";

} // namespace

String Portal::html_escape(const String &s) {
  String out;
  out.reserve(s.length() + 8);
  for (size_t i = 0; i < s.length(); i++) {
    char c = s[i];
    if (c == '&')
      out += "&amp;";
    else if (c == '<')
      out += "&lt;";
    else if (c == '>')
      out += "&gt;";
    else if (c == '"')
      out += "&quot;";
    else
      out += c;
  }
  return out;
}

void Portal::scan_networks() {
  networks_.clear();
  Serial.println("[portal] scanning Wi-Fi networks...");
  int n = WiFi.scanNetworks(false, false);
  for (int i = 0; i < n; i++) {
    String ssid = WiFi.SSID(i);
    if (ssid.isEmpty()) {
      continue;
    }
    int rssi = WiFi.RSSI(i);
    bool secure = WiFi.encryptionType(i) != WIFI_AUTH_OPEN;
    // Deduplicate same SSID keeping the strongest signal.
    bool merged = false;
    for (auto &ex : networks_) {
      if (ex.ssid == ssid) {
        if (rssi > ex.rssi) {
          ex.rssi = rssi;
        }
        merged = true;
        break;
      }
    }
    if (!merged) {
      networks_.push_back({ssid, rssi, secure});
    }
  }
  WiFi.scanDelete();
  std::sort(networks_.begin(), networks_.end(),
            [](const ScannedNetwork &a, const ScannedNetwork &b) { return a.rssi > b.rssi; });
  Serial.printf("[portal] found %u unique networks\n", static_cast<unsigned>(networks_.size()));
}

void Portal::begin_setup_ap(const DeviceConfig &current_cfg) {
  cfg_ = current_cfg;
  ap_mode_ = true;

  WiFi.mode(WIFI_AP_STA);
  WiFi.disconnect(true);
  delay(100);
  scan_networks();

  String ap = config_store::ap_ssid();
  WiFi.mode(WIFI_AP);
  WiFi.softAP(ap.c_str());
  delay(200);
  IPAddress ip = WiFi.softAPIP();
  Serial.printf("[portal] SoftAP '%s' started at %s\n", ap.c_str(), ip.toString().c_str());

  dns_.start(kDnsPort, "*", ip);

  server_.on("/", HTTP_GET, [this]() { server_.send(200, "text/html; charset=utf-8", render_setup_html()); });
  server_.on("/save", HTTP_POST, [this]() { handle_save(); });
  server_.on("/scan", HTTP_GET, [this]() { handle_rescan(); });
  // Redirect all captive portal probes (Android/iOS/Windows) to the setup form.
  server_.onNotFound([this]() {
    server_.sendHeader("Location", "http://192.168.4.1/", true);
    server_.send(302, "text/plain", "");
  });
  server_.begin();
  started_ = true;
}

void Portal::begin_status_server(const DeviceConfig &cfg, const HaierAC &ac, const BotWSClient &ws) {
  cfg_ = cfg;
  ac_ = &ac;
  ws_ = &ws;
  ap_mode_ = false;

  server_.on("/", HTTP_GET, [this]() { server_.send(200, "text/html; charset=utf-8", render_status_html()); });
  server_.on("/update", HTTP_POST, [this]() { handle_ota_done(); }, [this]() { handle_ota_upload(); });
  server_.onNotFound([this]() { server_.send(404, "text/plain", "Not found"); });
  server_.begin();
  started_ = true;
}

void Portal::loop() {
  if (!started_) {
    return;
  }
  if (ap_mode_) {
    dns_.processNextRequest();
  }
  server_.handleClient();
  if (pending_reboot_ && millis() >= reboot_at_ms_) {
    ESP.restart();
  }
}

String Portal::render_setup_html() {
  String h;
  h.reserve(4096);
  h += "<!DOCTYPE html><html lang='ru'><head><meta charset='utf-8'>";
  h += "<meta name='viewport' content='width=device-width,initial-scale=1'>";
  h += "<title>Настройка Domovoy AC</title>";
  h += kStyleCSS;
  h += "</head><body>";
  h += "<h1>❄️ Настройка кондиционера</h1>";
  h += "<p class='muted'>ID устройства: <code>" + config_store::device_id() + "</code> · FW " FW_VERSION "</p>";

  h += "<div class='card'><h2>1. Выберите Wi-Fi сеть (2,4 ГГц)</h2>";
  if (networks_.empty()) {
    h += "<p class='muted'>Сети не найдены. Введите SSID вручную или нажмите «Обновить».</p>";
  } else {
    for (const auto &n : networks_) {
      String esc = html_escape(n.ssid);
      h += "<div class='net' onclick=\"document.getElementById('ssid').value=this.dataset.ssid\" data-ssid=\"" +
           esc + "\"><span>" + (n.secure ? "🔒 " : "🔓 ") + esc + "</span><span class='muted'>" +
           String(n.rssi) + " дБм</span></div>";
    }
  }
  h += "<a class='btn btn-sec' href='/scan'>🔄 Сканировать сети заново</a></div>";

  h += "<div class='card'><h2>2. Параметры подключения</h2>";
  h += "<form method='POST' action='/save'>";
  h += "<label for='ssid'>Wi-Fi сеть (SSID)</label>";
  h += "<input id='ssid' name='ssid' required value=\"" + html_escape(cfg_.ssid) + "\">";

  h += "<label for='pass'>Пароль Wi-Fi</label>";
  h += "<input id='pass' name='pass' type='password' value=\"" + html_escape(cfg_.pass) + "\">";

  h += "<label for='url'>Адрес сервера бота</label>";
  h += "<input id='url' name='url' required placeholder='wss://bot.example.com/esp/ws' value=\"" +
       html_escape(cfg_.server_url) + "\">";

  h += "<label for='token'>Токен дома (из ESP_HOMES)</label>";
  h += "<input id='token' name='token' required type='password' value=\"" + html_escape(cfg_.token) + "\">";

  h += "<label for='name'>Имя устройства в Telegram</label>";
  h += "<input id='name' name='name' required placeholder='Кондиционер зал' value=\"" +
       html_escape(cfg_.device_name) + "\">";

  h += "<label for='proto'>Протокол Haier UART</label><select id='proto' name='proto'>";
  auto opt = [&](const char *v, const char *lbl) {
    h += "<option value='" + String(v) + "'" + (cfg_.protocol == v ? " selected" : "") + ">" +
         String(lbl) + "</option>";
  };
  opt("auto", "Автоопределение (hOn → SmartAir2)");
  opt("hon", "hOn (с сервисными датчиками)");
  opt("smartair2", "SmartAir2");
  h += "</select>";

  h += "<label for='txpwr'>Мощность Wi-Fi (для ESP32-C3 SuperMini)</label><select id='txpwr' name='txpwr'>";
  auto popt = [&](int v, const char *lbl) {
    h += "<option value='" + String(v) + "'" + (cfg_.tx_power_dbm == v ? " selected" : "") + ">" +
         String(lbl) + "</option>";
  };
  popt(8, "8,5 дБм (близко к роутеру)");
  popt(11, "11 дБм (рекомендуется для SuperMini)");
  popt(15, "15 дБм");
  popt(19, "19,5 дБм (максимум)");
  h += "</select>";

  h += "<button type='submit'>💾 Сохранить и перезагрузить</button>";
  h += "</form></div>";
  h += "<p class='muted'>Сброс к заводским настройкам: удерживайте кнопку сброса (GPIO3 или BOOT) 5 секунд.</p>";
  h += "</body></html>";
  return h;
}

void Portal::handle_rescan() {
  WiFi.mode(WIFI_AP_STA);
  scan_networks();
  WiFi.mode(WIFI_AP);
  server_.sendHeader("Location", "/", true);
  server_.send(302, "text/plain", "");
}

void Portal::handle_save() {
  DeviceConfig next = cfg_;
  next.ssid = server_.arg("ssid");
  next.ssid.trim();
  next.pass = server_.arg("pass");
  next.server_url = server_.arg("url");
  next.server_url.trim();
  next.token = server_.arg("token");
  next.token.trim();
  next.device_name = server_.arg("name");
  next.device_name.trim();
  next.protocol = server_.arg("proto");
  next.tx_power_dbm = server_.arg("txpwr").toInt();

  if (!next.is_configured() || !config_store::parse_ws_url(next.server_url).valid) {
    server_.send(400, "text/html; charset=utf-8",
                 "<!DOCTYPE html><meta charset='utf-8'><body><p>Проверьте поля: SSID, корректный wss:// адрес, токен и имя обязательны.</p><a href='/'>← Назад</a></body>");
    return;
  }

  config_store::save(next);
  server_.send(200, "text/html; charset=utf-8",
               String("<!DOCTYPE html><meta charset='utf-8'>") + kStyleCSS +
                   "<body><div class='card'><h1>✅ Сохранено</h1><p>Устройство <b>" +
                   html_escape(next.device_name) + "</b> (<code>" + config_store::device_id() +
                   "</code>) перезагружается и подключается к Wi-Fi.</p></div></body>");
  pending_reboot_ = true;
  reboot_at_ms_ = millis() + 1500;
}

String Portal::render_status_html() {
  String h;
  h.reserve(3072);
  h += "<!DOCTYPE html><html lang='ru'><head><meta charset='utf-8'>";
  h += "<meta name='viewport' content='width=device-width,initial-scale=1'>";
  h += "<meta http-equiv='refresh' content='10'>";
  h += "<title>" + html_escape(cfg_.device_name) + "</title>";
  h += kStyleCSS;
  h += "</head><body>";
  h += "<h1>❄️ " + html_escape(cfg_.device_name) + "</h1>";
  h += "<p class='muted'>ID: <code>" + config_store::device_id() + "</code> · FW " FW_VERSION "</p>";

  h += "<div class='card'><h2>Сеть и бот</h2><table>";
  h += "<tr><td>Wi-Fi</td><td>" + html_escape(WiFi.SSID()) + " (" + String(WiFi.RSSI()) + " дБм)</td></tr>";
  h += "<tr><td>IP</td><td>" + WiFi.localIP().toString() + "</td></tr>";
  h += "<tr><td>WebSocket</td><td>" + String((ws_ && ws_->is_connected()) ? "🟢 подключён" : "🔴 нет связи") + "</td></tr>";
  h += "<tr><td>Сервер</td><td><code>" + html_escape(cfg_.server_url) + "</code></td></tr>";
  h += "</table></div>";

  if (ac_) {
    const ACState &st = ac_->state();
    const HaierDiagnostics &d = ac_->diagnostics();
    h += "<div class='card'><h2>Кондиционер (UART)</h2><table>";
    h += "<tr><td>Протокол</td><td>" + html_escape(d.active_proto) + " (CRC: " + (d.use_crc ? "да" : "нет") + ")</td></tr>";
    h += "<tr><td>BigData</td><td>" + String(d.big_data_ok ? "✅ да" : "—") + "</td></tr>";
    h += "<tr><td>Кадры TX / RX</td><td>" + String(d.tx_frames) + " / " + String(d.rx_frames) + "</td></tr>";
    if (!d.device_version.isEmpty()) {
      h += "<tr><td>Версия платы</td><td>" + html_escape(d.device_version) + "</td></tr>";
    }
    if (st.valid) {
      h += "<tr><td>Питание</td><td>" + String(st.power ? "🟢 вкл" : "⚫ выкл") + "</td></tr>";
      h += "<tr><td>Режим / уставка</td><td>" + html_escape(st.mode) + " / " + String(st.target, 1) + " °C</td></tr>";
      if (st.has_room) {
        h += "<tr><td>В комнате</td><td>" + String(st.room, 1) + " °C</td></tr>";
      }
      for (const auto &s : st.sensors) {
        h += "<tr><td>" + html_escape(s.key) + "</td><td>" + String(s.value, 1) + "</td></tr>";
      }
    } else {
      h += "<tr><td>Состояние</td><td>⏳ нет ответа по UART</td></tr>";
    }
    if (!d.last_error.isEmpty()) {
      h += "<tr><td>Последняя ошибка</td><td>" + html_escape(d.last_error) + "</td></tr>";
    }
    h += "</table>";
    if (!d.last_status_hex.isEmpty()) {
      h += "<p class='muted'>Последний STATUS:<br><code>" + d.last_status_hex + "</code></p>";
    }
    h += "</div>";
  }

  h += "<div class='card'><h2>Обновление прошивки (OTA)</h2>";
  h += "<form method='POST' action='/update' enctype='multipart/form-data'>";
  h += "<input type='file' name='firmware' accept='.bin' required>";
  h += "<button type='submit'>⬆️ Загрузить .bin</button></form></div>";
  h += "</body></html>";
  return h;
}

void Portal::handle_ota_upload() {
  HTTPUpload &up = server_.upload();
  if (up.status == UPLOAD_FILE_START) {
    Serial.printf("[ota] start: %s\n", up.filename.c_str());
    if (!Update.begin(UPDATE_SIZE_UNKNOWN)) {
      Update.printError(Serial);
    }
  } else if (up.status == UPLOAD_FILE_WRITE) {
    if (Update.write(up.buf, up.currentSize) != up.currentSize) {
      Update.printError(Serial);
    }
  } else if (up.status == UPLOAD_FILE_END) {
    if (Update.end(true)) {
      Serial.printf("[ota] success: %u bytes\n", up.totalSize);
    } else {
      Update.printError(Serial);
    }
  }
}

void Portal::handle_ota_done() {
  if (Update.hasError()) {
    server_.send(500, "text/plain; charset=utf-8", "Ошибка обновления прошивки");
    return;
  }
  server_.send(200, "text/html; charset=utf-8",
               String("<!DOCTYPE html><meta charset='utf-8'>") + kStyleCSS +
                   "<body><div class='card'><h1>✅ Прошивка обновлена</h1><p>Устройство перезагружается…</p></div></body>");
  pending_reboot_ = true;
  reboot_at_ms_ = millis() + 1000;
}
