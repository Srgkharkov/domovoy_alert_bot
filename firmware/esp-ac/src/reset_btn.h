#pragma once

#include <Arduino.h>

// Watches both external reset button (GPIO3) and onboard BOOT button (GPIO9).
// Holding either button continuously for RESET_HOLD_MS triggers a factory reset.
class ResetButton {
public:
  void begin();
  // Returns true once when a button has been held for RESET_HOLD_MS.
  bool poll();
  // Returns true while any reset button is currently held down.
  bool is_held() const { return pressed_; }

private:
  bool pressed_ = false;
  uint32_t pressed_since_ = 0;
  bool triggered_ = false;
};
