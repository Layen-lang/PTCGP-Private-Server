package battle

import (
	"errors"
	"fmt"
	"net"
	"sync"
	"time"
)

// EngineDevicePort is the device-side port the engine host connects to; the
// panel maps it with `adb reverse tcp:47023 tcp:<EnginePort(serial)>`.
const EngineDevicePort = 47023

type engineListener struct {
	listener net.Listener
	port     int
}

type engineConn struct {
	serial  string
	conn    net.Conn
	mu      sync.Mutex
	ready   bool
	version string
	since   time.Time
}

func (e *engineConn) send(frame []byte) {
	e.mu.Lock()
	defer e.mu.Unlock()
	_ = e.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := e.conn.Write(frame); err != nil {
		_ = e.conn.Close()
	}
}

// EnginePort returns the loopback port that receives the engine host of the
// given device, listening on first use. Each device has its own port so a
// connection identifies the device it comes from.
func (h *Hub) EnginePort(serial string) (int, error) {
	if serial == "" {
		return 0, errors.New("a device serial is required")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if existing := h.listeners[serial]; existing != nil {
		return existing.port, nil
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("listen for the PvP engine link: %w", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	h.listeners[serial] = &engineListener{listener: listener, port: port}
	go h.accept(serial, listener)
	h.logger.Info("PvP engine link listening", "device", serial, "port", port)
	return port, nil
}

// CloseEngine stops a device's engine listener, e.g. when it leaves local mode.
func (h *Hub) CloseEngine(serial string) {
	h.mu.Lock()
	listener := h.listeners[serial]
	delete(h.listeners, serial)
	engine := h.engines[serial]
	h.mu.Unlock()
	if listener != nil {
		_ = listener.listener.Close()
	}
	if engine != nil {
		_ = engine.conn.Close()
	}
}

func (h *Hub) accept(serial string, listener net.Listener) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		go h.serveEngine(serial, conn)
	}
}

func (h *Hub) serveEngine(serial string, conn net.Conn) {
	engine := &engineConn{serial: serial, conn: conn, since: time.Now()}
	// adb reverse accepts device connections even before the game answers;
	// the engine is usable once it says hello.
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	kind, payload, err := readFrame(conn)
	if err != nil || kind != frameHello {
		_ = conn.Close()
		return
	}
	hello, err := decodeEngineEvent(kind, payload)
	if err != nil || hello.version != engineProtocolVersion {
		h.logger.Warn("PvP engine host rejected", "device", serial, "version", hello.version, "error", err)
		_ = conn.Close()
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	engine.ready = true
	engine.version = hello.message
	h.mu.Lock()
	previous := h.engines[serial]
	h.engines[serial] = engine
	h.mu.Unlock()
	if previous != nil {
		_ = previous.conn.Close()
	}
	h.logger.Info("PvP engine host connected", "device", serial, "version", hello.message)
	for {
		kind, payload, err := readFrame(conn)
		if err != nil {
			break
		}
		event, err := decodeEngineEvent(kind, payload)
		if err != nil {
			h.logger.Warn("invalid PvP engine frame", "device", serial, "error", err)
			continue
		}
		h.handleEngineEvent(serial, event)
	}
	_ = conn.Close()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.engines[serial] != engine {
		return
	}
	delete(h.engines, serial)
	h.logger.Info("PvP engine host disconnected", "device", serial)
	for _, battle := range h.battles {
		if battle.engine != serial || battle.finished || !battle.running {
			continue
		}
		// The host's game stopped: its player loses.
		outcome := Outcome{State: stateForceEnd, Reason: "engine host disconnected"}
		for _, seat := range battle.Seats {
			if seat.Player.Serial == serial {
				outcome.Winner = 2 - seat.index
				outcome.State = stateDisconnected
			}
		}
		h.finishLocked(battle, outcome)
	}
}

func (h *Hub) handleEngineEvent(serial string, event engineEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	battle := h.battles[event.battleID]
	if battle == nil || battle.engine != serial {
		return
	}
	switch event.kind {
	case frameCreated:
		if !event.ok {
			h.logger.Error("PvP engine could not create the battle", "battle_id", battle.ID, "error", event.message)
			h.finishLocked(battle, Outcome{State: stateForceEnd, Reason: "engine: " + event.message})
			return
		}
		h.logger.Info("PvP battle running", "battle_id", battle.ID, "device", serial)
	case frameInitial:
		if seat := battle.seatFor(event.target); seat != nil {
			h.logger.Info("PvP initial snapshot", "battle_id", battle.ID, "seat", event.target, "cursor", event.progressID, "has_hints", len(event.next) > 0)
			if event.progressID == 0 {
				seat.initialSnapshot = &event
				return
			}
			seat.replayBase = event.progressID
			if event.remaining != nil {
				battle.remaining = event.remaining
			}
			seat.send(initialData(event, nil))
		}
	case frameProgress:
		if event.remaining != nil {
			battle.remaining = event.remaining
		}
		if seat := battle.seatFor(event.target); seat != nil {
			if initial := seat.initialSnapshot; initial != nil {
				// InitialData carries the pre-setup snapshot together with the
				// commands and private action hints that advance it to cursor 1.
				initial.progressID = event.progressID
				initial.hasNext, initial.next = event.hasNext, event.next
				if event.remaining != nil {
					initial.remaining = event.remaining
				}
				battle.remaining = initial.remaining
				seat.replayBase = event.progressID
				seat.send(initialData(*initial, event.items))
				h.logger.Info("PvP opening progress delivered", "battle_id", battle.ID, "seat", event.target, "cursor", event.progressID, "progress_count", len(event.items), "has_hints", len(event.next) > 0)
				seat.initialSnapshot = nil
				return
			}
			message := gameProgress(event)
			seat.rememberProgress(event.progressID, message)
			if seat.gameStarted {
				seat.send(message)
			} else {
				seat.pending = append(seat.pending, message)
			}
		}
	case frameActionResult:
		if seat := battle.seatFor(event.target); seat != nil {
			seat.send(actionResult(event.status))
		}
	case frameFinished:
		h.finishLocked(battle, Outcome{State: event.state, Winner: int(event.winner), Conceded: int(event.conceded), Record: event.record})
	}
}

func (b *Battle) seatFor(target int) *Seat {
	if target < 1 || target > 2 {
		return nil
	}
	return b.Seats[target-1]
}

// startEngineLocked creates the battle on an engine host once both players joined.
func (h *Hub) startEngineLocked(battle *Battle) {
	if battle.running || battle.finished {
		return
	}
	serial := h.engineForLocked(battle)
	if serial == "" {
		h.finishLocked(battle, Outcome{State: stateForceEnd, Reason: ErrNoEngine.Error()})
		return
	}
	battle.engine = serial
	battle.running = true
	if battle.joinTimer != nil {
		battle.joinTimer.Stop()
	}
	h.engines[serial].send(encodeCreate(battle.ID, randomSeed(), h.options.Timers, battle.Seats))
	h.logger.Info("PvP battle sent to engine host", "battle_id", battle.ID, "device", serial)
}

// EngineStatus describes one device's engine host for the panel.
type EngineStatus struct {
	Serial    string    `json:"serial"`
	Port      int       `json:"port"`
	Connected bool      `json:"connected"`
	Version   string    `json:"version,omitempty"`
	Since     time.Time `json:"since,omitempty"`
	Battles   int       `json:"battles"`
}
