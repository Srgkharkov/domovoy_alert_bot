#include "reset_btn.h"

#include "pins.h"

void ResetButton::begin() {
  pinMode(PIN_RESET_EXT, INPUT_PULLUP);
  pinMode(PIN_RESET_BOOT, INPUT_PULLUP);
}

bool ResetButton::poll() {
  bool low = (digitalRead(PIN_RESET_EXT) == LOW) || (digitalRead(PIN_RESET_BOOT) == LOW);
  uint32_t now = millis();

  if (!low) {
    pressed_ = false;
    triggered_ = false;
    return false;
  }
  if (!pressed_) {
    pressed_ = true;
    pressed_since_ = now;
    return false;
  }
  if (!triggered_ && (now - pressed_since_) >= RESET_HOLD_MS) {
    triggered_ = true;
    return true;
  }
  return false;
}
