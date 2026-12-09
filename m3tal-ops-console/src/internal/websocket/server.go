package websocket

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/config"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/security"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/terminal"
)

// Server handles authenticated WebSocket terminal upgrades and bidirectional streaming.
type Server struct {
	auth     *security.AuthManager
	sessions *terminal.SessionManager
	cfgFn    func() config.Config
	audit    *security.AuditLogger
}

// NewServer constructs a WebSocket terminal Server.
func NewServer(auth *security.AuthManager, sessions *terminal.SessionManager, cfgFn func() config.Config, audit *security.AuditLogger) *Server {
	return &Server{
		auth:     auth,
		sessions: sessions,
		cfgFn:    cfgFn,
		audit:    audit,
	}
}

type outboundMsg struct {
	msgType int
	payload []byte
}

// ServeHTTP handles GET /api/v1/ws/terminal?session_id=<id>.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	cfg := s.cfgFn()
	ip := security.ClientIP(r)
	if !s.auth.AllowRateLimit("ws:" + ip) {
		http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
		return
	}
	if !security.CheckOrigin(r, cfg.AllowedOrigins) {
		s.logAudit("ws.origin", "", "", "deny", "origin rejected", ip)
		http.Error(w, "origin forbidden", http.StatusForbidden)
		return
	}

	principal, selectedProto, err := s.auth.AuthenticateWebSocket(r)
	if err != nil {
		s.logAudit("ws.auth", "", "", "deny", err.Error(), ip)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	sessionID := r.URL.Query().Get("session_id")
	if sessionID == "" {
		http.Error(w, "missing session_id", http.StatusBadRequest)
		return
	}
	sess, err := s.sessions.GetAuthorized(sessionID, principal)
	if err != nil {
		s.logAudit("ws.attach", principal.Subject, sessionID, "deny", err.Error(), ip)
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}

	sub, history, err := sess.Subscribe()
	if err != nil {
		http.Error(w, err.Error(), http.StatusGone)
		return
	}

	upgrader := websocket.Upgrader{
		ReadBufferSize:  8192,
		WriteBufferSize: 8192,
		CheckOrigin: func(req *http.Request) bool {
			return security.CheckOrigin(req, s.cfgFn().AllowedOrigins)
		},
	}
	var respHeader http.Header
	if selectedProto != "" {
		respHeader = http.Header{"Sec-WebSocket-Protocol": []string{selectedProto}}
	}
	conn, err := upgrader.Upgrade(w, r, respHeader)
	if err != nil {
		sess.Unsubscribe(sub.ID)
		return
	}

	s.logAudit("ws.attach", principal.Subject, sessionID, "allow", "", ip)
	s.pumpConnection(conn, sess, sub, history, principal.Subject, ip)
}

func (s *Server) pumpConnection(conn *websocket.Conn, sess *terminal.Session, sub *terminal.Subscriber, history []byte, actor, ip string) {
	defer func() {
		sess.Unsubscribe(sub.ID)
		_ = conn.Close()
		s.logAudit("ws.detach", actor, sess.ID, "allow", "", ip)
	}()

	conn.SetReadLimit(MaxFrameBytes)
	_ = conn.SetReadDeadline(time.Now().Add(65 * time.Second))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(65 * time.Second))
	})

	outCh := make(chan outboundMsg, 256)
	done := make(chan struct{})
	var closeOnce sync.Once
	signalDone := func() { closeOnce.Do(func() { close(done) }) }

	enqueueControl := func(f ControlFrame) {
		f.Version = ProtocolVersion
		b, err := json.Marshal(f)
		if err != nil {
			return
		}
		select {
		case outCh <- outboundMsg{msgType: websocket.TextMessage, payload: b}:
		default:
		}
	}

	// Single dedicated writer goroutine to guarantee gorilla/websocket write safety.
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		pingTicker := time.NewTicker(25 * time.Second)
		defer pingTicker.Stop()

		if len(history) > 0 {
			frame := append([]byte{BinaryFrameData}, history...)
			_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := conn.WriteMessage(websocket.BinaryMessage, frame); err != nil {
				signalDone()
				return
			}
		}

		for {
			select {
			case <-done:
				return
			case msg := <-outCh:
				_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if err := conn.WriteMessage(msg.msgType, msg.payload); err != nil {
					signalDone()
					return
				}
			case chunk, ok := <-sub.Ch:
				if !ok {
					_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
					closedPayload, _ := json.Marshal(ControlFrame{Version: ProtocolVersion, Type: "status", State: string(sess.Summary().State)})
					_ = conn.WriteMessage(websocket.TextMessage, closedPayload)
					signalDone()
					return
				}
				frame := make([]byte, 1+len(chunk))
				frame[0] = BinaryFrameData
				copy(frame[1:], chunk)
				_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if err := conn.WriteMessage(websocket.BinaryMessage, frame); err != nil {
					signalDone()
					return
				}
			case <-pingTicker.C:
				_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
				if err := conn.WriteMessage(websocket.PingMessage, nil); err != nil {
					signalDone()
					return
				}
			}
		}
	}()

	enqueueControl(ControlFrame{Type: "status", State: string(terminal.StateRunning)})

	for {
		msgType, payload, err := conn.ReadMessage()
		if err != nil {
			signalDone()
			break
		}
		_ = conn.SetReadDeadline(time.Now().Add(65 * time.Second))

		if msgType == websocket.BinaryMessage {
			if len(payload) < 2 || payload[0] != BinaryFrameData {
				enqueueControl(ControlFrame{Type: "error", Message: "invalid binary terminal frame"})
				continue
			}
			if err := sess.WriteInput(payload[1:]); err != nil {
				enqueueControl(ControlFrame{Type: "error", Message: err.Error()})
			}
			continue
		}

		if msgType == websocket.TextMessage {
			frame, err := ParseControlFrame(payload)
			if err != nil {
				enqueueControl(ControlFrame{Type: "error", Message: err.Error()})
				continue
			}
			dispatchControlFrame(sess, frame, enqueueControl, signalDone)
		}
	}

	signalDone()
	<-writerDone
}

func dispatchControlFrame(
	sess *terminal.Session,
	frame ControlFrame,
	enqueueControl func(ControlFrame),
	signalDone func(),
) {
	switch frame.Type {
	case "input":
		if err := sess.WriteInput([]byte(frame.Data)); err != nil {
			enqueueControl(ControlFrame{Type: "error", Message: err.Error()})
		}
	case "resize":
		if err := sess.Resize(frame.Cols, frame.Rows); err != nil {
			enqueueControl(ControlFrame{Type: "error", Message: err.Error()})
		}
	case "signal":
		sig, _ := ParseSignal(frame.Signal)
		if err := sess.Signal(sig); err != nil {
			enqueueControl(ControlFrame{Type: "error", Message: err.Error()})
		}
	case "heartbeat":
		enqueueControl(ControlFrame{Type: "pong"})
	case "close":
		sess.Close(terminal.StateClosed)
		signalDone()
	}
}

func (s *Server) logAudit(action, actor, target, outcome, reason, ip string) {
	if s.audit == nil {
		return
	}
	s.audit.Log(security.AuditEvent{
		Category: "session",
		Action:   action,
		Actor:    actor,
		Target:   target,
		Outcome:  outcome,
		Reason:   reason,
		SourceIP: ip,
	})
}
