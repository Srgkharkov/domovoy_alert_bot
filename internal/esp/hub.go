// Package esp implements a WebSocket hub for local ESP32 devices behind NAT.
//
// Each ESP32 board initiates an outbound WSS connection to /esp/ws using the
// home's Bearer token, announces its hardware-derived device_id and name in a
// "hello" frame, pushes "state" updates whenever readings or AC settings change,
// and executes "cmd" requests replying with "ack".
package esp

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

var (
	// ErrOffline means the ESP device has no active WebSocket connection.
	ErrOffline = errors.New("esp device offline")
	// ErrNotConfirmed means the command was sent (or attempted) but the device
	// did not confirm execution in time.
	ErrNotConfirmed = errors.New("esp device did not confirm command")
)

const (
	defaultPingInterval = 30 * time.Second
	defaultPongWait     = 75 * time.Second
	defaultHelloWait    = 15 * time.Second
	defaultWriteWait    = 10 * time.Second
	defaultCmdTimeout   = 15 * time.Second
	maxMessageBytes     = 16 * 1024
)

// ClimateState is the reported state of an air conditioner attached to an ESP.
type ClimateState struct {
	Power  bool     `json:"power"`
	Mode   string   `json:"mode"`           // cool | heat | dry | fan | auto
	Target float64  `json:"target"`         // °C
	Room   *float64 `json:"room,omitempty"` // °C, nil if unknown
	Min    float64  `json:"min,omitempty"`  // °C
	Max    float64  `json:"max,omitempty"`  // °C
}

// SensorReading is one diagnostic or external sensor value reported by an ESP.
type SensorReading struct {
	Key   string  `json:"key"`
	Label string  `json:"label,omitempty"`
	Unit  string  `json:"unit,omitempty"`
	Value float64 `json:"value"`
}

// Device is the hub's view of one registered ESP32 board.
type Device struct {
	HomeID       string          `json:"home_id"`
	ID           string          `json:"device_id"`
	Name         string          `json:"name"`
	Model        string          `json:"model,omitempty"`
	Firmware     string          `json:"fw,omitempty"`
	Capabilities []string        `json:"capabilities,omitempty"`
	Online       bool            `json:"-"`
	LastSeen     time.Time       `json:"last_seen"`
	Climate      *ClimateState   `json:"climate,omitempty"`
	Sensors      []SensorReading `json:"sensors,omitempty"`
}

// HasCapability reports whether the device advertised cap in its hello message.
func (d Device) HasCapability(cap string) bool {
	return slices.Contains(d.Capabilities, cap)
}

func (d Device) clone() Device {
	out := d
	if d.Capabilities != nil {
		out.Capabilities = append([]string(nil), d.Capabilities...)
	}
	if d.Climate != nil {
		c := *d.Climate
		if c.Room != nil {
			r := *c.Room
			c.Room = &r
		}
		out.Climate = &c
	}
	if d.Sensors != nil {
		out.Sensors = append([]SensorReading(nil), d.Sensors...)
	}
	return out
}

// ClimateCommand updates one or more AC fields; nil/empty fields are untouched.
type ClimateCommand struct {
	Power  *bool    `json:"power,omitempty"`
	Mode   string   `json:"mode,omitempty"`
	Target *float64 `json:"target,omitempty"`
}

// Wire protocol frames.
type inMessage struct {
	Type         string          `json:"type"`
	DeviceID     string          `json:"device_id,omitempty"`
	Name         string          `json:"name,omitempty"`
	Model        string          `json:"model,omitempty"`
	Firmware     string          `json:"fw,omitempty"`
	Capabilities []string        `json:"capabilities,omitempty"`
	ReqID        string          `json:"req_id,omitempty"`
	OK           bool            `json:"ok,omitempty"`
	Retryable    *bool           `json:"retryable,omitempty"`
	Error        string          `json:"error,omitempty"`
	Climate      *ClimateState   `json:"climate,omitempty"`
	Sensors      []SensorReading `json:"sensors,omitempty"`
}

type outCommand struct {
	Type   string   `json:"type"`
	ReqID  string   `json:"req_id"`
	Action string   `json:"action"`
	Power  *bool    `json:"power,omitempty"`
	Mode   string   `json:"mode,omitempty"`
	Target *float64 `json:"target,omitempty"`
}

type ackResult struct {
	ok        bool
	retryable bool
	errMsg    string
}

type clientConn struct {
	ws      *websocket.Conn
	homeID  string
	devID   string
	send    chan []byte
	done    chan struct{}
	closeMu sync.Once

	pendMu  sync.Mutex
	pending map[string]chan ackResult
}

func (c *clientConn) close() {
	c.closeMu.Do(func() {
		close(c.done)
		_ = c.ws.Close()
		c.pendMu.Lock()
		for id, ch := range c.pending {
			close(ch)
			delete(c.pending, id)
		}
		c.pendMu.Unlock()
	})
}

// Options configures a Hub.
type Options struct {
	// Tokens maps home ID -> shared Bearer token for ESP boards in that home.
	Tokens map[string]string
	// StorePath persists known devices so offline boards remain visible after restarts.
	StorePath    string
	PingInterval time.Duration
	PongWait     time.Duration
	HelloWait    time.Duration
	CmdTimeout   time.Duration
	Log          *slog.Logger
}

// Hub manages WebSocket connections from ESP32 devices across configured homes.
type Hub struct {
	tokens       map[string]string
	storePath    string
	pingInterval time.Duration
	pongWait     time.Duration
	helloWait    time.Duration
	cmdTimeout   time.Duration
	log          *slog.Logger
	upgrader     websocket.Upgrader
	now          func() time.Time

	reqSeq atomic.Uint64

	mu      sync.RWMutex
	devices map[string]Device      // key: homeID + "\x00" + deviceID
	conns   map[string]*clientConn // active connections by the same key
}

// NewHub creates a Hub and loads any persisted device registry from StorePath.
func NewHub(opts Options) (*Hub, error) {
	h := &Hub{
		tokens:       make(map[string]string, len(opts.Tokens)),
		storePath:    opts.StorePath,
		pingInterval: orDur(opts.PingInterval, defaultPingInterval),
		pongWait:     orDur(opts.PongWait, defaultPongWait),
		helloWait:    orDur(opts.HelloWait, defaultHelloWait),
		cmdTimeout:   orDur(opts.CmdTimeout, defaultCmdTimeout),
		log:          opts.Log,
		upgrader: websocket.Upgrader{
			ReadBufferSize:  2048,
			WriteBufferSize: 2048,
			// ESP devices authenticate with Bearer token, not browser cookies.
			CheckOrigin: func(*http.Request) bool { return true },
		},
		now:     time.Now,
		devices: map[string]Device{},
		conns:   map[string]*clientConn{},
	}
	if h.log == nil {
		h.log = slog.Default()
	}
	for id, tok := range opts.Tokens {
		h.tokens[id] = tok
	}
	if h.storePath != "" {
		list, err := loadDevices(h.storePath)
		if err != nil {
			return nil, err
		}
		for _, d := range list {
			d.Online = false
			h.devices[deviceKey(d.HomeID, d.ID)] = d
		}
	}
	return h, nil
}

func orDur(v, def time.Duration) time.Duration {
	if v > 0 {
		return v
	}
	return def
}

func deviceKey(homeID, devID string) string {
	return homeID + "\x00" + devID
}

// authHome matches the Bearer token against configured home tokens in constant time.
func (h *Hub) authHome(r *http.Request) (string, bool) {
	hdr := strings.TrimSpace(r.Header.Get("Authorization"))
	tok, ok := strings.CutPrefix(hdr, "Bearer ")
	if !ok || tok == "" {
		return "", false
	}
	var matched string
	tokBytes := []byte(tok)
	for homeID, expected := range h.tokens {
		if subtle.ConstantTimeCompare(tokBytes, []byte(expected)) == 1 {
			matched = homeID
		}
	}
	return matched, matched != ""
}

// ServeHTTP upgrades an authenticated ESP32 WebSocket connection and serves it
// until it disconnects.
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	homeID, ok := h.authHome(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	ws, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		h.log.Warn("esp ws upgrade", "home", homeID, "err", err)
		return
	}
	ws.SetReadLimit(maxMessageBytes)

	// Wait for the initial "hello" frame announcing device_id and name.
	_ = ws.SetReadDeadline(time.Now().Add(h.helloWait))
	_, raw, err := ws.ReadMessage()
	if err != nil {
		h.log.Warn("esp hello read", "home", homeID, "err", err)
		_ = ws.Close()
		return
	}
	var hello inMessage
	if err := json.Unmarshal(raw, &hello); err != nil || hello.Type != "hello" ||
		strings.TrimSpace(hello.DeviceID) == "" || strings.TrimSpace(hello.Name) == "" {
		h.log.Warn("esp bad hello", "home", homeID, "type", hello.Type, "id", hello.DeviceID)
		_ = ws.Close()
		return
	}

	devID := strings.TrimSpace(hello.DeviceID)
	key := deviceKey(homeID, devID)
	conn := &clientConn{
		ws:      ws,
		homeID:  homeID,
		devID:   devID,
		send:    make(chan []byte, 16),
		done:    make(chan struct{}),
		pending: map[string]chan ackResult{},
	}

	var prev *clientConn
	h.mu.Lock()
	prev = h.conns[key]
	h.conns[key] = conn
	dev := h.devices[key]
	dev.HomeID = homeID
	dev.ID = devID
	dev.Name = strings.TrimSpace(hello.Name)
	if hello.Model != "" {
		dev.Model = strings.TrimSpace(hello.Model)
	}
	if hello.Firmware != "" {
		dev.Firmware = strings.TrimSpace(hello.Firmware)
	}
	if len(hello.Capabilities) > 0 {
		dev.Capabilities = append([]string(nil), hello.Capabilities...)
	}
	if hello.Climate != nil {
		dev.Climate = normalizeClimate(hello.Climate)
	}
	if hello.Sensors != nil {
		dev.Sensors = append([]SensorReading(nil), hello.Sensors...)
	}
	dev.Online = true
	dev.LastSeen = h.now()
	h.devices[key] = dev
	snapshot := h.allDevicesLocked()
	h.mu.Unlock()

	if prev != nil {
		prev.close()
	}
	h.persist(snapshot)
	h.log.Info("esp connected", "home", homeID, "device", devID, "name", dev.Name, "model", dev.Model, "fw", dev.Firmware)

	defer func() {
		conn.close()
		h.mu.Lock()
		if h.conns[key] == conn {
			delete(h.conns, key)
			if d, ok := h.devices[key]; ok {
				d.Online = false
				h.devices[key] = d
			}
		}
		h.mu.Unlock()
		h.log.Info("esp disconnected", "home", homeID, "device", devID, "name", dev.Name)
	}()

	go h.writeLoop(conn)
	h.readLoop(conn, key)
}

func (h *Hub) readLoop(conn *clientConn, key string) {
	_ = conn.ws.SetReadDeadline(time.Now().Add(h.pongWait))
	conn.ws.SetPongHandler(func(string) error {
		_ = conn.ws.SetReadDeadline(time.Now().Add(h.pongWait))
		return nil
	})
	for {
		_, raw, err := conn.ws.ReadMessage()
		if err != nil {
			if !websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
				h.log.Debug("esp read closed", "home", conn.homeID, "device", conn.devID, "err", err)
			}
			return
		}
		_ = conn.ws.SetReadDeadline(time.Now().Add(h.pongWait))

		var msg inMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			h.log.Warn("esp bad json", "home", conn.homeID, "device", conn.devID, "err", err)
			continue
		}
		h.handleMessage(conn, key, msg)
	}
}

func (h *Hub) writeLoop(conn *clientConn) {
	ticker := time.NewTicker(h.pingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-conn.done:
			return
		case payload := <-conn.send:
			_ = conn.ws.SetWriteDeadline(time.Now().Add(defaultWriteWait))
			if err := conn.ws.WriteMessage(websocket.TextMessage, payload); err != nil {
				conn.close()
				return
			}
		case <-ticker.C:
			_ = conn.ws.SetWriteDeadline(time.Now().Add(defaultWriteWait))
			if err := conn.ws.WriteMessage(websocket.PingMessage, nil); err != nil {
				conn.close()
				return
			}
		}
	}
}

func (h *Hub) handleMessage(conn *clientConn, key string, msg inMessage) {
	switch msg.Type {
	case "state", "hello":
		h.updateState(key, msg, msg.Type == "hello")
	case "ack":
		if msg.Climate != nil || msg.Sensors != nil {
			h.updateState(key, msg, false)
		}
		retryable := true
		if msg.Retryable != nil {
			retryable = *msg.Retryable
		}
		conn.pendMu.Lock()
		ch, ok := conn.pending[msg.ReqID]
		if ok {
			delete(conn.pending, msg.ReqID)
		}
		conn.pendMu.Unlock()
		if ok {
			ch <- ackResult{ok: msg.OK, retryable: retryable, errMsg: msg.Error}
			close(ch)
		}
	default:
		h.log.Debug("esp unknown frame", "home", conn.homeID, "device", conn.devID, "type", msg.Type)
	}
}

func (h *Hub) updateState(key string, msg inMessage, meta bool) {
	h.mu.Lock()
	dev, ok := h.devices[key]
	if !ok {
		h.mu.Unlock()
		return
	}
	changed := false
	if meta {
		if msg.Name != "" && msg.Name != dev.Name {
			dev.Name = strings.TrimSpace(msg.Name)
			changed = true
		}
		if msg.Model != "" && msg.Model != dev.Model {
			dev.Model = strings.TrimSpace(msg.Model)
			changed = true
		}
		if msg.Firmware != "" && msg.Firmware != dev.Firmware {
			dev.Firmware = strings.TrimSpace(msg.Firmware)
			changed = true
		}
		if len(msg.Capabilities) > 0 {
			dev.Capabilities = append([]string(nil), msg.Capabilities...)
			changed = true
		}
	}
	if msg.Climate != nil {
		dev.Climate = normalizeClimate(msg.Climate)
		changed = true
	}
	if msg.Sensors != nil {
		dev.Sensors = append([]SensorReading(nil), msg.Sensors...)
		changed = true
	}
	dev.LastSeen = h.now()
	h.devices[key] = dev
	var snapshot []Device
	if changed {
		snapshot = h.allDevicesLocked()
	}
	h.mu.Unlock()

	if changed {
		h.persist(snapshot)
	}
}

func normalizeClimate(c *ClimateState) *ClimateState {
	out := *c
	if c.Room != nil {
		r := *c.Room
		out.Room = &r
	}
	if out.Min == 0 {
		out.Min = 16
	}
	if out.Max == 0 {
		out.Max = 30
	}
	return &out
}

// Devices returns all known devices of a home, sorted by name then ID.
func (h *Hub) Devices(homeID string) []Device {
	h.mu.RLock()
	defer h.mu.RUnlock()
	var out []Device
	for _, d := range h.devices {
		if d.HomeID == homeID {
			out = append(out, d.clone())
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// SetClimate sends a climate command to an online ESP board and waits for its ack.
func (h *Hub) SetClimate(ctx context.Context, homeID, deviceID string, cmd ClimateCommand) error {
	key := deviceKey(homeID, deviceID)
	h.mu.RLock()
	conn := h.conns[key]
	h.mu.RUnlock()
	if conn == nil {
		return ErrOffline
	}

	reqID := strconv.FormatUint(h.reqSeq.Add(1), 10)
	payload, err := json.Marshal(outCommand{
		Type:   "cmd",
		ReqID:  reqID,
		Action: "set_climate",
		Power:  cmd.Power,
		Mode:   cmd.Mode,
		Target: cmd.Target,
	})
	if err != nil {
		return err
	}

	ackCh := make(chan ackResult, 1)
	conn.pendMu.Lock()
	select {
	case <-conn.done:
		conn.pendMu.Unlock()
		return ErrOffline
	default:
		conn.pending[reqID] = ackCh
	}
	conn.pendMu.Unlock()

	defer func() {
		conn.pendMu.Lock()
		delete(conn.pending, reqID)
		conn.pendMu.Unlock()
	}()

	select {
	case conn.send <- payload:
	case <-conn.done:
		return ErrOffline
	case <-ctx.Done():
		return ctx.Err()
	}

	waitCtx, cancel := context.WithTimeout(ctx, h.cmdTimeout)
	defer cancel()

	select {
	case res, ok := <-ackCh:
		if !ok {
			return ErrNotConfirmed
		}
		if res.ok {
			return nil
		}
		if res.retryable {
			if res.errMsg != "" {
				return fmt.Errorf("%w: %s", ErrNotConfirmed, res.errMsg)
			}
			return ErrNotConfirmed
		}
		return fmt.Errorf("esp command rejected: %s", res.errMsg)
	case <-waitCtx.Done():
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrNotConfirmed
	}
}

// Close disconnects all active ESP clients.
func (h *Hub) Close() {
	h.mu.Lock()
	conns := make([]*clientConn, 0, len(h.conns))
	for _, c := range h.conns {
		conns = append(conns, c)
	}
	h.mu.Unlock()
	for _, c := range conns {
		c.close()
	}
}

func (h *Hub) allDevicesLocked() []Device {
	out := make([]Device, 0, len(h.devices))
	for _, d := range h.devices {
		out = append(out, d.clone())
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].HomeID != out[j].HomeID {
			return out[i].HomeID < out[j].HomeID
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (h *Hub) persist(devices []Device) {
	if h.storePath == "" {
		return
	}
	if err := saveDevices(h.storePath, devices); err != nil {
		h.log.Error("save esp devices", "path", h.storePath, "err", err)
	}
}
