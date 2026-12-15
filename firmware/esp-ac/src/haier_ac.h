#pragma once

#include <Arduino.h>
#include <functional>
#include <vector>

#include "haier_packets.h"
#include "protocol/haier_protocol.h"

struct DiagnosticSensor {
  String key;
  float value;
};

struct ACState {
  bool valid = false;
  bool power = false;
  String mode = "cool"; // cool | heat | dry | fan | auto
  float target = 22.0f;
  bool has_room = false;
  float room = 0.0f;
  float min_temp = 16.0f;
  float max_temp = 30.0f;
  std::vector<DiagnosticSensor> sensors;
};

struct ACCommand {
  bool has_power = false;
  bool power = false;
  String mode; // empty = keep current
  bool has_target = false;
  float target = 22.0f;
};

enum class HaierProtoMode {
  AUTO,
  HON,
  SMARTAIR2,
};

struct HaierDiagnostics {
  String configured_proto;
  String active_proto; // "detecting" | "hOn" | "SmartAir2"
  String device_version;
  String device_name;
  bool use_crc = false;
  bool big_data_ok = false;
  uint32_t rx_frames = 0;
  uint32_t tx_frames = 0;
  uint32_t last_rx_ms = 0;
  String last_error;
  String last_status_hex;
};

// Serial wrapper bridging Arduino HardwareSerial to HaierProtocol's ProtocolStream.
class ArduinoHaierStream : public haier_protocol::ProtocolStream {
public:
  explicit ArduinoHaierStream(HardwareSerial &serial) : serial_(serial) {}
  size_t available() noexcept override { return serial_.available(); }
  size_t read_array(uint8_t *data, size_t len) noexcept override {
    return serial_.readBytes(data, len);
  }
  void write_array(const uint8_t *data, size_t len) noexcept override {
    serial_.write(data, len);
  }

private:
  HardwareSerial &serial_;
};

// HaierAC handles both Haier hOn (with big_data service sensors) and SmartAir2
// over UART 9600 8N1 using pavlodn/HaierProtocol.
class HaierAC {
public:
  using StateCallback = std::function<void(const ACState &)>;
  using AckCallback = std::function<void(bool ok, bool retryable, const String &err, const ACState &)>;

  HaierAC();

  void begin(const String &protocol_pref);
  void loop();

  void set_state_callback(StateCallback cb) { on_state_ = std::move(cb); }

  // Queues a control change and invokes cb once the AC confirms via STATUS or times out.
  void send_command(const ACCommand &cmd, AckCallback cb);

  const ACState &state() const { return state_; }
  const HaierDiagnostics &diagnostics() const { return diag_; }
  bool is_online() const;
  String model_name() const;

private:
  enum class Phase {
    INIT_VERSION,
    INIT_DEVICE_ID,
    POLLING,
  };

  void reset_to_proto(HaierProtoMode active);
  void handle_version_answer(haier_protocol::FrameType req, haier_protocol::FrameType msg,
                             const uint8_t *data, size_t size);
  void handle_device_id_answer(haier_protocol::FrameType req, haier_protocol::FrameType msg,
                               const uint8_t *data, size_t size);
  void handle_status_answer(haier_protocol::FrameType req, haier_protocol::FrameType msg,
                            const uint8_t *data, size_t size);
  void handle_timeout(haier_protocol::FrameType req);

  bool parse_hon_status(const uint8_t *data, size_t size);
  bool parse_sa2_status(const uint8_t *data, size_t size);
  void dispatch_pending_command();
  void finish_pending(bool ok, bool retryable, const String &err);
  void poll_status();

  static String hex_snippet(const uint8_t *data, size_t size, size_t max_bytes = 48);

  ArduinoHaierStream stream_;
  haier_protocol::ProtocolHandler proto_;

  HaierProtoMode pref_ = HaierProtoMode::AUTO;
  HaierProtoMode active_ = HaierProtoMode::HON;
  Phase phase_ = Phase::INIT_VERSION;
  bool use_crc_ = true;
  bool try_big_data_ = true;
  uint8_t init_attempts_ = 0;

  uint32_t last_poll_ms_ = 0;
  uint32_t last_init_ms_ = 0;

  bool has_hon_ctrl_ = false;
  haier_hon::ControlPacket last_hon_ctrl_{};
  bool has_sa2_ctrl_ = false;
  haier_sa2::ControlPacket last_sa2_ctrl_{};

  bool has_pending_ = false;
  bool pending_sent_ = false;
  uint32_t pending_started_ms_ = 0;
  ACCommand pending_cmd_{};
  AckCallback pending_cb_;

  ACState state_{};
  HaierDiagnostics diag_{};
  StateCallback on_state_;
};
