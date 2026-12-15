#include "haier_ac.h"

#include <cmath>
#include <cstring>

#include "pins.h"

using namespace haier_protocol;

namespace {

constexpr uint32_t kPollIntervalMs = 5000;
constexpr uint32_t kInitIntervalMs = 2000;
constexpr uint32_t kCommandTimeoutMs = 8000;
constexpr uint32_t kOnlineTimeoutMs = 30000;

String hon_mode_to_str(uint8_t m) {
  switch (static_cast<haier_hon::Mode>(m)) {
  case haier_hon::Mode::COOL:
    return "cool";
  case haier_hon::Mode::HEAT:
    return "heat";
  case haier_hon::Mode::DRY:
  case haier_hon::Mode::HEALTHY_DRY:
    return "dry";
  case haier_hon::Mode::FAN:
    return "fan";
  case haier_hon::Mode::AUTO:
  default:
    return "auto";
  }
}

bool str_to_hon_mode(const String &s, haier_hon::Mode &out) {
  if (s == "cool") {
    out = haier_hon::Mode::COOL;
    return true;
  }
  if (s == "heat") {
    out = haier_hon::Mode::HEAT;
    return true;
  }
  if (s == "dry") {
    out = haier_hon::Mode::DRY;
    return true;
  }
  if (s == "fan") {
    out = haier_hon::Mode::FAN;
    return true;
  }
  if (s == "auto") {
    out = haier_hon::Mode::AUTO;
    return true;
  }
  return false;
}

String sa2_mode_to_str(uint8_t m) {
  switch (static_cast<haier_sa2::Mode>(m)) {
  case haier_sa2::Mode::COOL:
    return "cool";
  case haier_sa2::Mode::HEAT:
    return "heat";
  case haier_sa2::Mode::DRY:
    return "dry";
  case haier_sa2::Mode::FAN:
    return "fan";
  case haier_sa2::Mode::AUTO:
  default:
    return "auto";
  }
}

bool str_to_sa2_mode(const String &s, haier_sa2::Mode &out) {
  if (s == "cool") {
    out = haier_sa2::Mode::COOL;
    return true;
  }
  if (s == "heat") {
    out = haier_sa2::Mode::HEAT;
    return true;
  }
  if (s == "dry") {
    out = haier_sa2::Mode::DRY;
    return true;
  }
  if (s == "fan") {
    out = haier_sa2::Mode::FAN;
    return true;
  }
  if (s == "auto") {
    out = haier_sa2::Mode::AUTO;
    return true;
  }
  return false;
}

bool state_changed(const ACState &a, const ACState &b) {
  if (a.valid != b.valid || a.power != b.power || a.mode != b.mode ||
      fabsf(a.target - b.target) >= 0.1f || a.has_room != b.has_room ||
      (a.has_room && fabsf(a.room - b.room) >= 0.25f) ||
      a.sensors.size() != b.sensors.size()) {
    return true;
  }
  for (size_t i = 0; i < a.sensors.size(); i++) {
    if (a.sensors[i].key != b.sensors[i].key ||
        fabsf(a.sensors[i].value - b.sensors[i].value) >= 0.4f) {
      return true;
    }
  }
  return false;
}

} // namespace

HaierAC::HaierAC() : stream_(Serial1), proto_(stream_) {}

void HaierAC::begin(const String &protocol_pref) {
  Serial1.begin(AC_UART_BAUD, SERIAL_8N1, PIN_AC_RX, PIN_AC_TX);

  diag_.configured_proto = protocol_pref;
  if (protocol_pref == "hon") {
    pref_ = HaierProtoMode::HON;
    reset_to_proto(HaierProtoMode::HON);
  } else if (protocol_pref == "smartair2") {
    pref_ = HaierProtoMode::SMARTAIR2;
    reset_to_proto(HaierProtoMode::SMARTAIR2);
  } else {
    pref_ = HaierProtoMode::AUTO;
    reset_to_proto(HaierProtoMode::HON);
    diag_.active_proto = "detecting";
  }

  proto_.set_answer_timeout(1200);
  proto_.set_cooldown_interval(400);

  proto_.set_answer_handler(FrameType::GET_DEVICE_VERSION,
                            [this](FrameType req, FrameType msg, const uint8_t *d, size_t n) {
                              handle_version_answer(req, msg, d, n);
                              return HandlerError::HANDLER_OK;
                            });
  proto_.set_answer_handler(FrameType::GET_DEVICE_ID,
                            [this](FrameType req, FrameType msg, const uint8_t *d, size_t n) {
                              handle_device_id_answer(req, msg, d, n);
                              return HandlerError::HANDLER_OK;
                            });
  proto_.set_answer_handler(FrameType::CONTROL,
                            [this](FrameType req, FrameType msg, const uint8_t *d, size_t n) {
                              handle_status_answer(req, msg, d, n);
                              return HandlerError::HANDLER_OK;
                            });
  proto_.set_default_timeout_handler([this](FrameType req) {
    handle_timeout(req);
    return HandlerError::HANDLER_OK;
  });

  // Acknowledge unsolicited frames (remote handset changes, alarm reports) so
  // the AC board stays happy and trigger an immediate status poll.
  proto_.set_default_message_handler([this](FrameType type, const uint8_t *, size_t) {
    diag_.rx_frames++;
    diag_.last_rx_ms = millis();
    if (type == FrameType::ALARM_STATUS || type == FrameType::REPORT ||
        type == FrameType::HANDSET_CHANGE_NOTIFICATION ||
        type == FrameType::GET_NETWORK_STATUS) {
      proto_.send_answer(HaierMessage(FrameType::CONFIRM), use_crc_);
      if (type == FrameType::HANDSET_CHANGE_NOTIFICATION || type == FrameType::REPORT) {
        last_poll_ms_ = 0; // re-read fresh state right away
      }
    } else {
      proto_.no_answer();
    }
    return HandlerError::HANDLER_OK;
  });
}

void HaierAC::reset_to_proto(HaierProtoMode active) {
  active_ = active;
  phase_ = Phase::INIT_VERSION;
  init_attempts_ = 0;
  use_crc_ = (active == HaierProtoMode::HON);
  try_big_data_ = (active == HaierProtoMode::HON);
  diag_.active_proto = (active == HaierProtoMode::HON) ? "hOn" : "SmartAir2";
  diag_.use_crc = use_crc_;
  diag_.big_data_ok = false;
  last_init_ms_ = 0;
}

bool HaierAC::is_online() const {
  return state_.valid && diag_.last_rx_ms > 0 && (millis() - diag_.last_rx_ms) < kOnlineTimeoutMs;
}

String HaierAC::model_name() const {
  String proto = diag_.active_proto;
  if (proto == "detecting" || proto.isEmpty()) {
    return "Bergen Apollo Q (Haier)";
  }
  if (!diag_.device_name.isEmpty()) {
    return "Bergen Apollo Q (" + proto + " / " + diag_.device_name + ")";
  }
  return "Bergen Apollo Q (" + proto + ")";
}

void HaierAC::send_command(const ACCommand &cmd, AckCallback cb) {
  // Validate mode before queuing so invalid modes fail fast (non-retryable).
  if (!cmd.mode.isEmpty()) {
    haier_hon::Mode hm;
    if (!str_to_hon_mode(cmd.mode, hm)) {
      if (cb) {
        cb(false, false, "unknown mode: " + cmd.mode, state_);
      }
      return;
    }
  }
  if (has_pending_) {
    finish_pending(false, true, "superseded by newer command");
  }
  has_pending_ = true;
  pending_sent_ = false;
  pending_started_ms_ = millis();
  pending_cmd_ = cmd;
  pending_cb_ = std::move(cb);
}

void HaierAC::finish_pending(bool ok, bool retryable, const String &err) {
  if (!has_pending_) {
    return;
  }
  AckCallback cb = std::move(pending_cb_);
  has_pending_ = false;
  pending_sent_ = false;
  if (cb) {
    cb(ok, retryable, err, state_);
  }
}

void HaierAC::loop() {
  proto_.loop();
  uint32_t now = millis();

  if (has_pending_ && (now - pending_started_ms_) >= kCommandTimeoutMs) {
    diag_.last_error = "command ack timeout";
    finish_pending(false, true, "ac uart timeout");
  }

  if (proto_.is_waiting_for_answer() || proto_.get_outgoing_queue_size() > 0) {
    return;
  }

  switch (phase_) {
  case Phase::INIT_VERSION:
    if (last_init_ms_ == 0 || (now - last_init_ms_) >= kInitIntervalMs) {
      last_init_ms_ = now;
      init_attempts_++;
      if (active_ == HaierProtoMode::HON) {
        const uint8_t caps[2] = {0x00, 0x07};
        Serial.printf("[haier] INIT_VERSION (hOn, attempt %u)\n", init_attempts_);
        proto_.send_message(HaierMessage(FrameType::GET_DEVICE_VERSION, caps, sizeof(caps)), false);
      } else {
        const uint8_t caps[2] = {0x00, 0x00};
        Serial.printf("[haier] INIT_VERSION (SmartAir2, attempt %u)\n", init_attempts_);
        proto_.send_message(HaierMessage(FrameType::GET_DEVICE_VERSION, caps, sizeof(caps)), false);
      }
      diag_.tx_frames++;
    }
    break;

  case Phase::INIT_DEVICE_ID:
    if (last_init_ms_ == 0 || (now - last_init_ms_) >= kInitIntervalMs) {
      last_init_ms_ = now;
      Serial.println("[haier] INIT_DEVICE_ID");
      proto_.send_message(HaierMessage(FrameType::GET_DEVICE_ID), use_crc_);
      diag_.tx_frames++;
    }
    break;

  case Phase::POLLING:
    if (has_pending_ && !pending_sent_) {
      dispatch_pending_command();
      return;
    }
    if (last_poll_ms_ == 0 || (now - last_poll_ms_) >= kPollIntervalMs) {
      poll_status();
    }
    break;
  }
}

void HaierAC::poll_status() {
  last_poll_ms_ = millis();
  if (active_ == HaierProtoMode::HON) {
    uint16_t sub = try_big_data_ ? static_cast<uint16_t>(haier_hon::Subcommand::GET_BIG_DATA)
                                 : static_cast<uint16_t>(haier_hon::Subcommand::GET_USER_DATA);
    proto_.send_message(HaierMessage(FrameType::CONTROL, sub), use_crc_);
  } else {
    proto_.send_message(HaierMessage(FrameType::CONTROL, static_cast<uint16_t>(0x4D01)), use_crc_);
  }
  diag_.tx_frames++;
}

void HaierAC::dispatch_pending_command() {
  if (active_ == HaierProtoMode::HON) {
    if (!has_hon_ctrl_) {
      poll_status();
      return;
    }
    haier_hon::ControlPacket out = last_hon_ctrl_;
    if (pending_cmd_.has_power) {
      out.ac_power = pending_cmd_.power ? 1 : 0;
    }
    if (!pending_cmd_.mode.isEmpty()) {
      haier_hon::Mode m;
      if (str_to_hon_mode(pending_cmd_.mode, m)) {
        out.ac_mode = static_cast<uint8_t>(m);
      }
    }
    if (pending_cmd_.has_target) {
      int sp = static_cast<int>(roundf(pending_cmd_.target)) - 16;
      if (sp < 0)
        sp = 0;
      if (sp > 14)
        sp = 14;
      out.set_point = static_cast<uint8_t>(sp);
      out.half_degree = 0;
    }
    Serial.printf("[haier] send hOn control: pwr=%u mode=%u sp=%u\n", out.ac_power, out.ac_mode,
                  out.set_point + 16);
    proto_.send_message(
        HaierMessage(FrameType::CONTROL,
                     static_cast<uint16_t>(haier_hon::Subcommand::SET_GROUP_PARAMETERS),
                     reinterpret_cast<const uint8_t *>(&out), sizeof(out)),
        use_crc_);
    diag_.tx_frames++;
    pending_sent_ = true;
    return;
  }

  // SmartAir2
  if (!has_sa2_ctrl_) {
    if (pending_cmd_.has_power && pending_cmd_.mode.isEmpty() && !pending_cmd_.has_target) {
      uint16_t sub = pending_cmd_.power ? 0x4D02 : 0x4D03;
      proto_.send_message(HaierMessage(FrameType::CONTROL, sub), use_crc_);
      diag_.tx_frames++;
      pending_sent_ = true;
      return;
    }
    poll_status();
    return;
  }

  haier_sa2::ControlPacket out = last_sa2_ctrl_;
  out.cntrl = 0x00;
  if (pending_cmd_.has_power) {
    out.ac_power = pending_cmd_.power ? 1 : 0;
  }
  if (!pending_cmd_.mode.isEmpty()) {
    haier_sa2::Mode m;
    if (str_to_sa2_mode(pending_cmd_.mode, m)) {
      out.ac_mode = static_cast<uint8_t>(m);
    }
  }
  if (pending_cmd_.has_target) {
    int sp = static_cast<int>(roundf(pending_cmd_.target)) - 16;
    if (sp < 0)
      sp = 0;
    if (sp > 14)
      sp = 14;
    out.set_point = static_cast<uint8_t>(sp);
    out.half_degree = 0;
  }
  Serial.printf("[haier] send SmartAir2 control: pwr=%u mode=%u sp=%u\n", out.ac_power, out.ac_mode,
                out.set_point + 16);
  proto_.send_message(HaierMessage(FrameType::CONTROL, static_cast<uint16_t>(0x4D5F),
                                   reinterpret_cast<const uint8_t *>(&out), sizeof(out)),
                      use_crc_);
  diag_.tx_frames++;
  pending_sent_ = true;
}

void HaierAC::handle_version_answer(FrameType, FrameType msg, const uint8_t *data, size_t size) {
  diag_.rx_frames++;
  diag_.last_rx_ms = millis();

  if (msg == FrameType::INVALID) {
    if (pref_ == HaierProtoMode::AUTO && active_ == HaierProtoMode::HON) {
      Serial.println("[haier] hOn rejected with INVALID -> switching to SmartAir2");
      reset_to_proto(HaierProtoMode::SMARTAIR2);
      return;
    }
    // Some SmartAir2 boards reject 0x61 and respond directly to 0x01 0x4D01.
    if (active_ == HaierProtoMode::SMARTAIR2) {
      Serial.println("[haier] SmartAir2 0x61 INVALID -> jumping to status polling");
      phase_ = Phase::POLLING;
      return;
    }
    diag_.last_error = "version INVALID";
    return;
  }

  if (msg != FrameType::GET_DEVICE_VERSION_RESPONSE) {
    diag_.last_error = "unexpected version reply 0x" + String(static_cast<uint8_t>(msg), HEX);
    return;
  }

  if (active_ == HaierProtoMode::HON && size >= sizeof(haier_hon::DeviceVersionAnswer)) {
    haier_hon::DeviceVersionAnswer ans{};
    memcpy(&ans, data, sizeof(ans));
    char pv[9] = {0};
    char dn[9] = {0};
    memcpy(pv, ans.protocol_version, 8);
    memcpy(dn, ans.device_name, 8);
    diag_.device_version = String(pv);
    diag_.device_version.trim();
    diag_.device_name = String(dn);
    diag_.device_name.trim();
    use_crc_ = (ans.functions[1] & 0x04) != 0;
    diag_.use_crc = use_crc_;
    diag_.active_proto = "hOn";
    Serial.printf("[haier] hOn detected: proto=%s name=%s crc=%d\n", diag_.device_version.c_str(),
                  diag_.device_name.c_str(), use_crc_ ? 1 : 0);
    phase_ = Phase::INIT_DEVICE_ID;
    last_init_ms_ = 0;
    return;
  }

  // SmartAir2 version response (or shorter hOn response).
  if (size >= 39 && (data[38] & 0x04) != 0) {
    use_crc_ = true;
  } else {
    use_crc_ = false;
  }
  diag_.use_crc = use_crc_;
  diag_.active_proto = (active_ == HaierProtoMode::HON) ? "hOn" : "SmartAir2";
  phase_ = Phase::POLLING;
  last_poll_ms_ = 0;
}

void HaierAC::handle_device_id_answer(FrameType, FrameType msg, const uint8_t *, size_t) {
  diag_.rx_frames++;
  diag_.last_rx_ms = millis();
  if (msg == FrameType::GET_DEVICE_ID_RESPONSE || msg == FrameType::INVALID) {
    phase_ = Phase::POLLING;
    last_poll_ms_ = 0;
  }
}

void HaierAC::handle_status_answer(FrameType, FrameType msg, const uint8_t *data, size_t size) {
  diag_.rx_frames++;
  diag_.last_rx_ms = millis();

  if (msg == FrameType::INVALID) {
    if (active_ == HaierProtoMode::HON && try_big_data_) {
      Serial.println("[haier] GET_BIG_DATA unsupported -> falling back to GET_USER_DATA");
      try_big_data_ = false;
      diag_.big_data_ok = false;
      last_poll_ms_ = 0;
      return;
    }
    diag_.last_error = "control INVALID";
    if (has_pending_ && pending_sent_) {
      finish_pending(false, true, "ac rejected command");
    }
    return;
  }

  if (msg != FrameType::STATUS) {
    diag_.last_error = "unexpected status reply 0x" + String(static_cast<uint8_t>(msg), HEX);
    return;
  }

  diag_.last_status_hex = hex_snippet(data, size);
  bool ok = (active_ == HaierProtoMode::HON) ? parse_hon_status(data, size)
                                             : parse_sa2_status(data, size);
  if (!ok) {
    diag_.last_error = "short status packet (" + String(size) + " B)";
    return;
  }

  diag_.last_error = "";
  if (has_pending_ && pending_sent_) {
    finish_pending(true, false, "");
  }
}

void HaierAC::handle_timeout(FrameType req) {
  diag_.last_error = "timeout req 0x" + String(static_cast<uint8_t>(req), HEX);
  if (phase_ == Phase::INIT_VERSION) {
    if (pref_ == HaierProtoMode::AUTO && init_attempts_ >= 3) {
      HaierProtoMode next =
          (active_ == HaierProtoMode::HON) ? HaierProtoMode::SMARTAIR2 : HaierProtoMode::HON;
      Serial.printf("[haier] init timeout -> toggling auto-detect to %s\n",
                    next == HaierProtoMode::HON ? "hOn" : "SmartAir2");
      reset_to_proto(next);
      diag_.active_proto = "detecting";
    } else if (active_ == HaierProtoMode::SMARTAIR2 && init_attempts_ >= 2) {
      // Older SmartAir2 units sometimes skip 0x61 and only answer 0x4D01.
      phase_ = Phase::POLLING;
      last_poll_ms_ = 0;
    }
  } else if (phase_ == Phase::INIT_DEVICE_ID) {
    phase_ = Phase::POLLING;
    last_poll_ms_ = 0;
  }
}

bool HaierAC::parse_hon_status(const uint8_t *data, size_t size) {
  constexpr size_t kExtraSensorBytes = 4;
  constexpr size_t kBaseSize =
      2 + sizeof(haier_hon::ControlPacket) + sizeof(haier_hon::SensorsPacket);
  constexpr size_t kFullBaseSize = kBaseSize + kExtraSensorBytes;

  if (size < kBaseSize) {
    return false;
  }

  uint16_t subtype = (static_cast<uint16_t>(data[0]) << 8) | data[1];

  haier_hon::ControlPacket ctrl{};
  haier_hon::SensorsPacket sens{};
  memcpy(&ctrl, data + 2, sizeof(ctrl));
  memcpy(&sens, data + 2 + sizeof(ctrl), sizeof(sens));

  last_hon_ctrl_ = ctrl;
  has_hon_ctrl_ = true;

  ACState next;
  next.valid = true;
  next.power = ctrl.ac_power != 0;
  next.mode = hon_mode_to_str(ctrl.ac_mode);
  next.target = static_cast<float>(ctrl.set_point) + 16.0f + (ctrl.half_degree ? 0.5f : 0.0f);
  next.has_room = true;
  next.room = static_cast<float>(sens.room_temperature) / 2.0f;
  next.min_temp = 16.0f;
  next.max_temp = 30.0f;

  if (sens.outdoor_temperature > 0 && sens.outdoor_temperature < 0xFF) {
    next.sensors.push_back({"outdoor_temp", static_cast<float>(sens.outdoor_temperature) - 64.0f});
  }
  if (sens.room_humidity > 0 && sens.room_humidity <= 100) {
    next.sensors.push_back({"humidity", static_cast<float>(sens.room_humidity)});
  }

  if (subtype == 0x7D01 && size >= kFullBaseSize + sizeof(haier_hon::BigDataPacket)) {
    diag_.big_data_ok = true;
    haier_hon::BigDataPacket bd{};
    memcpy(&bd, data + kFullBaseSize, sizeof(bd));

    if (bd.indoor_coil_temperature > 0 && bd.indoor_coil_temperature < 0xFF) {
      next.sensors.push_back(
          {"indoor_coil", static_cast<float>(bd.indoor_coil_temperature) / 2.0f - 20.0f});
    }
    if (bd.outdoor_coil_temperature > 0 && bd.outdoor_coil_temperature < 0xFF) {
      next.sensors.push_back(
          {"outdoor_coil", static_cast<float>(bd.outdoor_coil_temperature) - 64.0f});
    }
    if (bd.outdoor_defrost_temperature > 0 && bd.outdoor_defrost_temperature < 0xFF) {
      next.sensors.push_back(
          {"defrost_temp", static_cast<float>(bd.outdoor_defrost_temperature) - 64.0f});
    }
    if (bd.outdoor_in_air_temperature > 0 && bd.outdoor_in_air_temperature < 0xFF) {
      next.sensors.push_back(
          {"suction_temp", static_cast<float>(bd.outdoor_in_air_temperature) - 64.0f});
    }
    if (bd.outdoor_out_air_temperature > 0 && bd.outdoor_out_air_temperature < 0xFF) {
      next.sensors.push_back(
          {"discharge_temp", static_cast<float>(bd.outdoor_out_air_temperature) - 64.0f});
    }
    if (bd.compressor_frequency < 0x7F) {
      next.sensors.push_back({"compressor_hz", static_cast<float>(bd.compressor_frequency)});
    }
    uint16_t raw_curr =
        (static_cast<uint16_t>(bd.compressor_current[0]) << 8) | bd.compressor_current[1];
    // 0x01FF (51.1 A, all 9 bits set) is Haier's "sensor N/A" sentinel.
    if (raw_curr < 0x01FF) {
      next.sensors.push_back({"compressor_a", static_cast<float>(raw_curr) / 10.0f});
    }
    uint16_t raw_pwr = (static_cast<uint16_t>(bd.power[0]) << 8) | bd.power[1];
    if (raw_pwr > 0 && raw_pwr < 20000) {
      next.sensors.push_back({"power_w", static_cast<float>(raw_pwr)});
    }
    uint16_t raw_eev = (static_cast<uint16_t>(bd.expansion_valve_open_degree[0]) << 8) |
                       bd.expansion_valve_open_degree[1];
    if (raw_eev < 4095) {
      next.sensors.push_back({"eev_pct", roundf(static_cast<float>(raw_eev) * 100.0f / 4095.0f)});
    }
  }

  bool changed = state_changed(state_, next);
  state_ = std::move(next);
  if (changed && on_state_) {
    on_state_(state_);
  }
  return true;
}

bool HaierAC::parse_sa2_status(const uint8_t *data, size_t size) {
  if (size < 2 + sizeof(haier_sa2::ControlPacket)) {
    return false;
  }

  haier_sa2::ControlPacket ctrl{};
  memcpy(&ctrl, data + 2, sizeof(ctrl));
  last_sa2_ctrl_ = ctrl;
  has_sa2_ctrl_ = true;

  ACState next;
  next.valid = true;
  next.power = ctrl.ac_power != 0;
  next.mode = sa2_mode_to_str(ctrl.ac_mode);
  next.target = static_cast<float>(ctrl.set_point) + 16.0f + (ctrl.half_degree ? 0.5f : 0.0f);
  next.has_room = true;
  next.room = static_cast<float>(ctrl.room_temperature);
  next.min_temp = 16.0f;
  next.max_temp = 30.0f;

  if (ctrl.room_humidity > 0 && ctrl.room_humidity <= 100) {
    next.sensors.push_back({"humidity", static_cast<float>(ctrl.room_humidity)});
  }

  bool changed = state_changed(state_, next);
  state_ = std::move(next);
  if (changed && on_state_) {
    on_state_(state_);
  }
  return true;
}

String HaierAC::hex_snippet(const uint8_t *data, size_t size, size_t max_bytes) {
  size_t n = (size < max_bytes) ? size : max_bytes;
  String out;
  out.reserve(n * 3 + 4);
  char buf[4];
  for (size_t i = 0; i < n; i++) {
    snprintf(buf, sizeof(buf), i == 0 ? "%02X" : " %02X", data[i]);
    out += buf;
  }
  if (size > max_bytes) {
    out += " ...";
  }
  return out;
}
