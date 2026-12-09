# M3tal Ops Console — WebSocket Terminal Protocol (`m3tal-ops.v1`)

## 1. Handshake & Authentication
1. Client exchanges a Core-brokered ticket via `POST /api/v1/auth/exchange` -> receives `HttpOnly` `m3tal_ops_session` cookie and a single-use `ws_nonce`.
2. Client connects to `/api/v1/ws/terminal?session_id=<id>` (note: `session_id` is a session identifier, **never** a credential).
3. Client passes `Sec-WebSocket-Protocol: m3tal-ops.v1, m3tal-ticket.<ws_nonce>` (or relies on the `HttpOnly` same-origin cookie with `m3tal-ops.v1`).
4. Server validates `Origin` against same-origin and `allowed_origins`, consumes the single-use `ws_nonce`, verifies `session.OwnerSubject == principal.Subject`, and replies with `Sec-WebSocket-Protocol: m3tal-ops.v1`.

## 2. Frame Format

### Binary Frames (Hot-Path PTY I/O)
- Byte `0` = `0x01` (`FrameData`), Bytes `1..N` = raw UTF-8 terminal input (client → server) or PTY stdout bytes (server → client).

### Text Frames (JSON Control Messages)
```json
{
  "version": "m3tal-ops.v1",
  "type": "resize|signal|heartbeat|pong|status|error|close",
  "cols": 120,
  "rows": 36,
  "signal": "SIGINT|SIGTERM|SIGKILL|SIGHUP",
  "state": "running|detached|closed|expired|revoked",
  "message": "..."
}
```

### Validation & Backpressure
- Maximum incoming control/input frame size: `64 KiB`; malformed JSON, invalid dimensions (`<= 0` or `> 1000`), or unsupported frame types return a structured `error` frame and reject the message.
- Server maintains a `256 KiB` bounded circular scrollback buffer replayed immediately on attach/reconnect and drops oldest frames for stalled subscribers so memory remains strictly bounded.
- Ping/pong keepalive runs every `25s` with `60s` read deadline.
