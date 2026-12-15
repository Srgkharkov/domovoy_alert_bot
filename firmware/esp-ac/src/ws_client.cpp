#include "ws_client.h"

#include <ArduinoJson.h>

#ifndef FW_VERSION
#define FW_VERSION "dev"
#endif

namespace {

constexpr uint32_t kStateHeartbeatMs = 60000;

void fill_state(JsonObject root, const ACState &st) {
  if (!st.valid) {
    return;
  }
  JsonObject cl = root["climate"].to<JsonObject>();
  cl["power"] = st.power;
  cl["mode"] = st.mode;
  cl["target"] = st.target;
  if (st.has_room) {
    cl["room"] = st.room;
  }
  cl["min"] = st.min_temp;
  cl["max"] = st.max_temp;

  if (!st.sensors.empty()) {
    JsonArray arr = root["sensors"].to<JsonArray>();
    for (const auto &s : st.sensors) {
      JsonObject item = arr.add<JsonObject>();
      item["key"] = s.key;
      item["value"] = s.value;
    }
  }
}

} // namespace

void BotWSClient::begin(const DeviceConfig &cfg, HaierAC &ac) {
  cfg_ = cfg;
  ac_ = &ac;

  ParsedURL u = config_store::parse_ws_url(cfg_.server_url);
  if (!u.valid) {
    last_error_ = "invalid server_url";
    Serial.printf("[ws] invalid server_url: %s\n", cfg_.server_url.c_str());
    return;
  }

  auth_header_ = "Authorization: Bearer " + cfg_.token;
  ws_.setExtraHeaders(auth_header_.c_str());
  ws_.setReconnectInterval(5000);
  ws_.enableHeartbeat(25000, 10000, 2);
  ws_.onEvent([this](WStype_t type, uint8_t *payload, size_t length) {
    on_event(type, payload, length);
  });

  if (u.tls) {
    Serial.printf("[ws] connecting wss://%s:%u%s\n", u.host.c_str(), u.port, u.path.c_str());
    ws_.beginSSL(u.host.c_str(), u.port, u.path.c_str(), "", "");
  } else {
    Serial.printf("[ws] connecting ws://%s:%u%s\n", u.host.c_str(), u.port, u.path.c_str());
    ws_.begin(u.host.c_str(), u.port, u.path.c_str(), "");
  }
  started_ = true;
}

void BotWSClient::loop() {
  if (!started_) {
    return;
  }
  ws_.loop();
  if (connected_ && ac_ && ac_->state().valid &&
      (millis() - last_state_push_ms_) >= kStateHeartbeatMs) {
    send_state(ac_->state());
  }
}

void BotWSClient::on_event(WStype_t type, uint8_t *payload, size_t length) {
  switch (type) {
  case WStype_CONNECTED:
    connected_ = true;
    last_error_ = "";
    Serial.println("[ws] connected to bot");
    send_hello();
    break;
  case WStype_DISCONNECTED:
    if (connected_) {
      Serial.println("[ws] disconnected from bot");
    }
    connected_ = false;
    break;
  case WStype_TEXT:
    handle_text(payload, length);
    break;
  case WStype_ERROR:
    last_error_ = "ws error";
    Serial.println("[ws] transport error");
    break;
  default:
    break;
  }
}

void BotWSClient::send_hello() {
  JsonDocument doc;
  doc["type"] = "hello";
  doc["device_id"] = config_store::device_id();
  doc["name"] = cfg_.device_name;
  doc["model"] = ac_ ? ac_->model_name() : "Bergen Apollo Q";
  doc["fw"] = FW_VERSION;
  JsonArray caps = doc["capabilities"].to<JsonArray>();
  caps.add("climate");
  caps.add("sensors");
  if (ac_ && ac_->state().valid) {
    fill_state(doc.as<JsonObject>(), ac_->state());
  }
  String out;
  serializeJson(doc, out);
  ws_.sendTXT(out);
  last_state_push_ms_ = millis();
}

void BotWSClient::send_state(const ACState &st) {
  if (!connected_ || !st.valid) {
    return;
  }
  JsonDocument doc;
  doc["type"] = "state";
  fill_state(doc.as<JsonObject>(), st);
  String out;
  serializeJson(doc, out);
  ws_.sendTXT(out);
  last_state_push_ms_ = millis();
}

void BotWSClient::send_ack(const String &req_id, bool ok, bool retryable, const String &err,
                           const ACState &st) {
  if (!connected_) {
    return;
  }
  JsonDocument doc;
  doc["type"] = "ack";
  doc["req_id"] = req_id;
  doc["ok"] = ok;
  doc["retryable"] = retryable;
  if (!err.isEmpty()) {
    doc["error"] = err;
  }
  if (st.valid) {
    fill_state(doc.as<JsonObject>(), st);
  }
  String out;
  serializeJson(doc, out);
  ws_.sendTXT(out);
  last_state_push_ms_ = millis();
}

void BotWSClient::handle_text(const uint8_t *payload, size_t length) {
  JsonDocument doc;
  DeserializationError derr = deserializeJson(doc, payload, length);
  if (derr) {
    Serial.printf("[ws] bad json: %s\n", derr.c_str());
    return;
  }
  const char *msg_type = doc["type"] | "";
  if (strcmp(msg_type, "cmd") != 0) {
    return;
  }
  String req_id = doc["req_id"] | "";
  String action = doc["action"] | "";
  if (action != "set_climate") {
    send_ack(req_id, false, false, "unsupported action: " + action,
             ac_ ? ac_->state() : ACState{});
    return;
  }
  if (!ac_) {
    send_ack(req_id, false, true, "ac driver not ready", ACState{});
    return;
  }

  ACCommand cmd;
  if (doc["power"].is<bool>()) {
    cmd.has_power = true;
    cmd.power = doc["power"].as<bool>();
  }
  if (doc["mode"].is<const char *>()) {
    cmd.mode = doc["mode"].as<const char *>();
  }
  if (doc["target"].is<float>() || doc["target"].is<int>()) {
    cmd.has_target = true;
    cmd.target = doc["target"].as<float>();
  }

  ac_->send_command(cmd, [this, req_id](bool ok, bool retryable, const String &err,
                                        const ACState &st) {
    send_ack(req_id, ok, retryable, err, st);
  });
}
