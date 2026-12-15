#pragma once

#include <Arduino.h>
#include <WebSocketsClient.h>

#include "config_store.h"
#include "haier_ac.h"

class BotWSClient {
public:
  void begin(const DeviceConfig &cfg, HaierAC &ac);
  void loop();

  // Sends updated AC state immediately if connected.
  void send_state(const ACState &st);

  bool is_connected() const { return connected_; }
  const String &last_error() const { return last_error_; }

private:
  void on_event(WStype_t type, uint8_t *payload, size_t length);
  void send_hello();
  void send_ack(const String &req_id, bool ok, bool retryable, const String &err, const ACState &st);
  void handle_text(const uint8_t *payload, size_t length);

  WebSocketsClient ws_;
  DeviceConfig cfg_;
  HaierAC *ac_ = nullptr;
  String auth_header_;
  bool started_ = false;
  bool connected_ = false;
  uint32_t last_state_push_ms_ = 0;
  String last_error_;
};
