#pragma once

#include <Arduino.h>

// ESP32-C3 SuperMini pin assignments.
// Built-in blue LED is wired active-LOW on GPIO8.
constexpr int PIN_LED = 8;
constexpr bool LED_ACTIVE_LOW = true;

// Factory reset buttons (wired to GND, internal pull-up enabled).
// Hold either external GPIO3 or onboard BOOT (GPIO9) for 5 seconds to wipe NVS.
constexpr int PIN_RESET_EXT = 3;
constexpr int PIN_RESET_BOOT = 9;
constexpr uint32_t RESET_HOLD_MS = 5000;

// Hardware UART1 mapped to the SuperMini RX/TX silkscreen pins (leaves USB-CDC free).
// Check AC TX voltage with a multimeter first: use a level shifter/divider if it is 5V.
constexpr int PIN_AC_RX = 20;
constexpr int PIN_AC_TX = 21;
constexpr uint32_t AC_UART_BAUD = 9600;
