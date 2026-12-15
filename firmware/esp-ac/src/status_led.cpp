#include "status_led.h"

#include "pins.h"

void StatusLed::begin() {
  pinMode(PIN_LED, OUTPUT);
  write_led(false);
}

void StatusLed::set_mode(LedMode mode) {
  mode_ = mode;
}

void StatusLed::write_led(bool on) {
  digitalWrite(PIN_LED, (LED_ACTIVE_LOW ? !on : on) ? HIGH : LOW);
}

void StatusLed::loop() {
  uint32_t now = millis();
  bool on = false;

  switch (mode_) {
  case LedMode::SETUP_AP:
    on = ((now / 200) % 2) == 0;
    break;
  case LedMode::CONNECTING:
    on = ((now / 600) % 2) == 0;
    break;
  case LedMode::ONLINE_NO_AC: {
    uint32_t phase = now % 3000;
    on = (phase < 100) || (phase >= 250 && phase < 350);
    break;
  }
  case LedMode::ONLINE_OK:
    on = (now % 10000) < 50;
    break;
  case LedMode::RESETTING:
    on = ((now / 80) % 2) == 0;
    break;
  }
  write_led(on);
}

void StatusLed::flash_reset_ack() {
  for (int i = 0; i < 12; i++) {
    write_led((i % 2) == 0);
    delay(80);
  }
  write_led(false);
}
