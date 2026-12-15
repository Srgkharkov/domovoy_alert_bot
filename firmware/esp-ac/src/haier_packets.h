#pragma once

#include <cstdint>

// Packet structures for Haier UART protocols (hOn and SmartAir2), matching the
// wire layouts documented by paveldn/HaierProtocol and ESPHome's haier component.

namespace haier_hon {

enum class Mode : uint8_t {
  AUTO = 0x00,
  COOL = 0x01,
  DRY = 0x02,
  HEALTHY_DRY = 0x03,
  HEAT = 0x04,
  ENERGY_SAVING = 0x05,
  FAN = 0x06,
};

enum class Subcommand : uint16_t {
  GET_USER_DATA = 0x4D01,
  GET_BIG_DATA = 0x4DFE,
  SET_GROUP_PARAMETERS = 0x6001,
};

struct __attribute__((packed)) ControlPacket {
  uint8_t set_point; // Target temperature with 16 C offset (0 = 16 C)
  uint8_t vertical_swing_mode : 4;
  uint8_t reserved2 : 4;
  uint8_t fan_mode : 3;
  uint8_t special_mode : 2;
  uint8_t ac_mode : 3;
  uint8_t reserved4;
  uint8_t ten_degree : 1;
  uint8_t display_status : 1;
  uint8_t half_degree : 1;
  uint8_t intelligence_status : 1;
  uint8_t pmv_status : 1;
  uint8_t use_fahrenheit : 1;
  uint8_t reserved5 : 1;
  uint8_t steri_clean : 1;
  uint8_t ac_power : 1;
  uint8_t health_mode : 1;
  uint8_t electric_heating_status : 1;
  uint8_t fast_mode : 1;
  uint8_t quiet_mode : 1;
  uint8_t sleep_mode : 1;
  uint8_t lock_remote : 1;
  uint8_t beeper_status : 1;
  uint8_t target_humidity;
  uint8_t horizontal_swing_mode : 3;
  uint8_t reserved8 : 3;
  uint8_t human_sensing_status : 2;
  uint8_t change_filter : 1;
  uint8_t reserved9 : 7;
  uint8_t fresh_air_status : 1;
  uint8_t humidification_status : 1;
  uint8_t pm2p5_cleaning_status : 1;
  uint8_t ch2o_cleaning_status : 1;
  uint8_t self_cleaning_status : 1;
  uint8_t light_status : 1;
  uint8_t energy_saving_status : 1;
  uint8_t cleaning_time_status : 1;
};
static_assert(sizeof(ControlPacket) == 10, "hOn ControlPacket must be 10 bytes");

struct __attribute__((packed)) SensorsPacket {
  uint8_t room_temperature;    // 0.5 C step
  uint8_t room_humidity;       // 0..100 %
  uint8_t outdoor_temperature; // 1 C step, -64 C offset
  uint8_t pm2p5_level : 2;
  uint8_t air_quality : 2;
  uint8_t human_sensing : 2;
  uint8_t reserved14 : 1;
  uint8_t ac_type : 1;
  uint8_t error_status;
  uint8_t operation_source : 2;
  uint8_t operation_mode_hk : 2;
  uint8_t reserved16 : 3;
  uint8_t err_confirmation : 1;
  uint16_t total_cleaning_time;
  uint16_t indoor_pm2p5_value;
  uint16_t outdoor_pm2p5_value;
  uint16_t ch2o_value;
  uint16_t voc_value;
  uint16_t co2_value;
};
static_assert(sizeof(SensorsPacket) == 18, "hOn SensorsPacket must be 18 bytes");

// BigData follows 4 extra sensor bytes after SensorsPacket in 0x7D01 responses.
struct __attribute__((packed)) BigDataPacket {
  uint8_t power[2];                    // W (big-endian)
  uint8_t indoor_coil_temperature;     // 0.5 C step, -20 C offset
  uint8_t outdoor_out_air_temperature; // 1 C step, -64 C offset (discharge)
  uint8_t outdoor_coil_temperature;    // 1 C step, -64 C offset
  uint8_t outdoor_in_air_temperature;  // 1 C step, -64 C offset (suction)
  uint8_t outdoor_defrost_temperature; // 1 C step, -64 C offset
  uint8_t compressor_frequency;        // Hz
  uint8_t compressor_current[2];       // 0.1 A step (big-endian)
  uint8_t outdoor_fan_status : 2;
  uint8_t defrost_status : 2;
  uint8_t reserved39 : 4;
  uint8_t compressor_status : 2;
  uint8_t indoor_fan_status : 2;
  uint8_t four_way_valve_status : 2;
  uint8_t indoor_electric_heating_status : 2;
  uint8_t expansion_valve_open_degree[2]; // 0..4095 (big-endian)
};
static_assert(sizeof(BigDataPacket) == 14, "hOn BigDataPacket must be 14 bytes");

struct __attribute__((packed)) DeviceVersionAnswer {
  char protocol_version[8];
  char software_version[8];
  uint8_t encryption[3];
  char hardware_version[8];
  uint8_t reserved;
  char device_name[8];
  uint8_t functions[2];
};
static_assert(sizeof(DeviceVersionAnswer) == 38, "hOn DeviceVersionAnswer must be 38 bytes");

} // namespace haier_hon

namespace haier_sa2 {

enum class Mode : uint8_t {
  AUTO = 0x00,
  COOL = 0x01,
  HEAT = 0x02,
  FAN = 0x03,
  DRY = 0x04,
};

struct __attribute__((packed)) ControlPacket {
  uint8_t room_temp_hi;
  uint8_t room_temperature; // 1 C step
  uint8_t humidity_hi;
  uint8_t room_humidity; // 0..100 %
  uint8_t reserved14;
  uint8_t cntrl; // 0x7F in AC->ESP, 0x00 in ESP->AC
  uint8_t reserved16;
  uint8_t reserved17;
  uint8_t reserved18;
  uint8_t reserved19;
  uint8_t reserved20;
  uint8_t ac_mode;
  uint8_t reserved22;
  uint8_t fan_mode;
  uint8_t reserved24;
  uint8_t swing_mode;
  uint8_t reserved26_a : 3;
  uint8_t use_fahrenheit : 1;
  uint8_t reserved26_b : 3;
  uint8_t lock_remote : 1;
  uint8_t ac_power : 1;
  uint8_t reserved27_a : 2;
  uint8_t health_mode : 1;
  uint8_t compressor : 1;
  uint8_t half_degree : 1;
  uint8_t ten_degree : 1;
  uint8_t reserved27_b : 1;
  uint8_t reserved28;
  uint8_t use_swing_bits : 1;
  uint8_t turbo_mode : 1;
  uint8_t quiet_mode : 1;
  uint8_t horizontal_swing : 1;
  uint8_t vertical_swing : 1;
  uint8_t display_status : 1;
  uint8_t reserved29 : 2;
  uint8_t reserved30;
  uint8_t reserved31;
  uint8_t set_point_hi;
  uint8_t set_point; // Target temperature with 16 C offset
};
static_assert(sizeof(ControlPacket) == 24, "SmartAir2 ControlPacket must be 24 bytes");

} // namespace haier_sa2
