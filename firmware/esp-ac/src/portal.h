#pragma once

#include <Arduino.h>
#include <DNSServer.h>
#include <WebServer.h>
#include <vector>

#include "config_store.h"
#include "haier_ac.h"
#include "ws_client.h"

struct ScannedNetwork {
  String ssid;
  int rssi;
  bool secure;
};

// Portal serves two modes:
//   1) Setup AP mode: scans Wi-Fi networks, opens SoftAP + DNS Captive Portal,
//      saves Wi-Fi, server URL, home token, device name & protocol to NVS.
//   2) LAN Status mode: lightweight local status page (diagnostics + HTTP OTA
//      firmware upload) once connected to home Wi-Fi.
class Portal {
public:
  // Starts Wi-Fi scan, SoftAP, DNS hijack and HTTP config form.
  void begin_setup_ap(const DeviceConfig &current_cfg);

  // Starts LAN status & OTA page on port 80 while running normally.
  void begin_status_server(const DeviceConfig &cfg, const HaierAC &ac, const BotWSClient &ws);

  void loop();

private:
  void scan_networks();
  String render_setup_html();
  String render_status_html();
  void handle_save();
  void handle_rescan();
  void handle_ota_upload();
  void handle_ota_done();

  static String html_escape(const String &s);

  WebServer server_{80};
  DNSServer dns_;
  bool ap_mode_ = false;
  bool started_ = false;
  bool pending_reboot_ = false;
  uint32_t reboot_at_ms_ = 0;

  DeviceConfig cfg_;
  const HaierAC *ac_ = nullptr;
  const BotWSClient *ws_ = nullptr;
  std::vector<ScannedNetwork> networks_;
};
