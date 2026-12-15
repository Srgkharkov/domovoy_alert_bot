#pragma once

#include <Arduino.h>

enum class LedMode {
  SETUP_AP,     // Fast blink: waiting for user on captive portal
  CONNECTING,   // Slow blink: connecting to Wi-Fi or bot server
  ONLINE_NO_AC, // Double pulse every 3s: bot connected, waiting for AC UART
  ONLINE_OK,    // Short 50ms flash every 10s: everything healthy, stays dark at night
  RESETTING,    // Rapid flicker: factory reset triggered
};

class StatusLed {
public:
  void begin();
  void set_mode(LedMode mode);
  void loop();
  void flash_reset_ack();

private:
  void write_led(bool on);
  LedMode mode_ = LedMode::CONNECTING;
};
