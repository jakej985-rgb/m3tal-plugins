import React, { useEffect, useRef, useState } from 'react';
import { Terminal } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import { SearchAddon } from '@xterm/addon-search';
import { WebLinksAddon } from '@xterm/addon-web-links';
import '@xterm/xterm/css/xterm.css';
import { Copy, ClipboardPaste, RefreshCw, Search, X } from 'lucide-react';
import type { SessionSummary, TerminalPreferences } from '../types';
import { OpsAPIClient } from '../api/client';

interface TerminalPaneProps {
  client: OpsAPIClient;
  session: SessionSummary;
  initialNonce?: string;
  prefs: TerminalPreferences;
  isActive: boolean;
  onStatusChange: (state: string) => void;
}

const FRAME_DATA = 0x01;

export const TerminalPane: React.FC<TerminalPaneProps> = ({
  client,
  session,
  initialNonce,
  prefs,
  isActive,
  onStatusChange,
}) => {
  const hostRef = useRef<HTMLDivElement | null>(null);
  const termRef = useRef<Terminal | null>(null);
  const fitRef = useRef<FitAddon | null>(null);
  const searchRef = useRef<SearchAddon | null>(null);
  const wsRef = useRef<WebSocket | null>(null);
  const nonceRef = useRef<string | undefined>(initialNonce);
  const prefsRef = useRef<TerminalPreferences>(prefs);
  prefsRef.current = prefs;

  const [connState, setConnState] = useState<'connecting' | 'connected' | 'disconnected' | 'error'>('connecting');
  const [connErr, setConnErr] = useState<string>('');
  const [showSearch, setShowSearch] = useState(false);
  const [searchQuery, setSearchQuery] = useState('');
  const [ctrlLatched, setCtrlLatched] = useState(false);
  const [altLatched, setAltLatched] = useState(false);
  const [reconnectSeq, setReconnectSeq] = useState(0);

  const ctrlRef = useRef(false);
  const altRef = useRef(false);
  ctrlRef.current = ctrlLatched;
  altRef.current = altLatched;

  const isTouchDevice =
    typeof window !== 'undefined' &&
    (('ontouchstart' in window) || navigator.maxTouchPoints > 0 || window.innerWidth < 768);
  const showToolbar =
    prefs.showMobileToolbar === 'always' || (prefs.showMobileToolbar === 'auto' && isTouchDevice);

  const sendInputBytes = (bytes: Uint8Array) => {
    const ws = wsRef.current;
    if (!ws || ws.readyState !== WebSocket.OPEN) return;
    const frame = new Uint8Array(1 + bytes.length);
    frame[0] = FRAME_DATA;
    frame.set(bytes, 1);
    ws.send(frame);
  };

  const sendText = (text: string) => {
    let out = text;
    if (ctrlRef.current && text.length === 1) {
      const code = text.toUpperCase().charCodeAt(0);
      if (code >= 64 && code <= 95) {
        out = String.fromCharCode(code - 64);
      }
      setCtrlLatched(false);
    } else if (altRef.current && text.length === 1) {
      out = '\x1b' + text;
      setAltLatched(false);
    }
    sendInputBytes(new TextEncoder().encode(out));
  };

  const sendSignal = (sig: string) => {
    const ws = wsRef.current;
    if (ws && ws.readyState === WebSocket.OPEN) {
      ws.send(JSON.stringify({ version: 'm3tal-ops.v1', type: 'signal', signal: sig }));
    }
  };

  useEffect(() => {
    if (!hostRef.current) return;

    const term = new Terminal({
      cursorBlink: prefs.cursorBlink,
      cursorStyle: prefs.cursorStyle,
      fontSize: prefs.fontSize,
      fontFamily: prefs.fontFamily,
      scrollback: prefs.scrollback,
      theme: {
        background: '#080b0f',
        foreground: '#e6edf3',
        cursor: '#3b82f6',
        selectionBackground: 'rgba(59, 130, 246, 0.35)',
        black: '#1f2937',
        red: '#ef4444',
        green: '#22c55e',
        yellow: '#f59e0b',
        blue: '#3b82f6',
        magenta: '#a855f7',
        cyan: '#06b6d4',
        white: '#e5e7eb',
      },
      allowProposedApi: true,
    });

    const fit = new FitAddon();
    const search = new SearchAddon();
    const links = new WebLinksAddon();
    term.loadAddon(fit);
    term.loadAddon(search);
    term.loadAddon(links);
    term.open(hostRef.current);
    fit.fit();

    termRef.current = term;
    fitRef.current = fit;
    searchRef.current = search;

    term.attachCustomKeyEventHandler((ev) => {
      if (ev.type === 'keydown' && ev.ctrlKey && ev.shiftKey) {
        const key = ev.key.toUpperCase();
        const sc = prefsRef.current.shortcuts;
        if (key === (sc?.searchKey || 'F').toUpperCase()) {
          ev.preventDefault();
          setShowSearch((prev) => !prev);
          return false;
        }
        if (key === (sc?.copyKey || 'C').toUpperCase() && term.hasSelection()) {
          ev.preventDefault();
          void navigator.clipboard?.writeText(term.getSelection());
          return false;
        }
        if (key === (sc?.pasteKey || 'V').toUpperCase()) {
          ev.preventDefault();
          void navigator.clipboard?.readText().then((txt) => sendText(txt));
          return false;
        }
      }
      return true;
    });

    const dataDisp = term.onData((data) => sendText(data));
    const resizeDisp = term.onResize(({ cols, rows }) => {
      const ws = wsRef.current;
      if (ws && ws.readyState === WebSocket.OPEN) {
        ws.send(JSON.stringify({ version: 'm3tal-ops.v1', type: 'resize', cols, rows }));
      }
    });

    const doFit = () => {
      try {
        fit.fit();
      } catch {
        // ignore layout transitions
      }
    };
    const ro = new ResizeObserver(doFit);
    ro.observe(hostRef.current);
    window.visualViewport?.addEventListener('resize', doFit);

    let cancelled = false;
    let heartbeatTimer: number | undefined;

    const connect = async () => {
      setConnState('connecting');
      setConnErr('');
      try {
        let nonce = nonceRef.current;
        nonceRef.current = undefined;
        if (!nonce) {
          nonce = await client.issueWSNonce();
        }
        if (cancelled) return;

        const ws = new WebSocket(client.buildTerminalWSURL(session.id), [
          'm3tal-ops.v1',
          `m3tal-ticket.${nonce}`,
        ]);
        ws.binaryType = 'arraybuffer';
        wsRef.current = ws;

        ws.onopen = () => {
          if (cancelled) {
            ws.close();
            return;
          }
          setConnState('connected');
          doFit();
          ws.send(
            JSON.stringify({
              version: 'm3tal-ops.v1',
              type: 'resize',
              cols: term.cols,
              rows: term.rows,
            }),
          );
          heartbeatTimer = window.setInterval(() => {
            if (ws.readyState === WebSocket.OPEN) {
              ws.send(JSON.stringify({ version: 'm3tal-ops.v1', type: 'heartbeat' }));
            }
          }, 25000);
        };

        ws.onmessage = (ev) => {
          if (ev.data instanceof ArrayBuffer) {
            const view = new Uint8Array(ev.data);
            if (view.length > 1 && view[0] === FRAME_DATA) {
              term.write(view.subarray(1));
            }
            return;
          }
          if (typeof ev.data === 'string') {
            try {
              const frame = JSON.parse(ev.data);
              if (frame.type === 'status' && frame.state) {
                onStatusChange(frame.state);
              } else if (frame.type === 'error' && frame.message) {
                setConnErr(frame.message);
              }
            } catch {
              // ignore non-JSON control text
            }
          }
        };

        ws.onerror = () => {
          if (!cancelled) {
            setConnState('error');
            setConnErr('WebSocket connection error');
          }
        };

        ws.onclose = () => {
          if (heartbeatTimer) window.clearInterval(heartbeatTimer);
          if (!cancelled) {
            setConnState('disconnected');
          }
        };
      } catch (err) {
        if (!cancelled) {
          setConnState('error');
          setConnErr(err instanceof Error ? err.message : 'Failed to connect terminal');
        }
      }
    };

    void connect();

    return () => {
      cancelled = true;
      if (heartbeatTimer) window.clearInterval(heartbeatTimer);
      window.visualViewport?.removeEventListener('resize', doFit);
      ro.disconnect();
      dataDisp.dispose();
      resizeDisp.dispose();
      wsRef.current?.close();
      wsRef.current = null;
      term.dispose();
    };
  }, [session.id, reconnectSeq]);

  useEffect(() => {
    const term = termRef.current;
    if (!term) return;
    term.options.fontSize = prefs.fontSize;
    term.options.fontFamily = prefs.fontFamily;
    term.options.cursorStyle = prefs.cursorStyle;
    term.options.cursorBlink = prefs.cursorBlink;
    term.options.scrollback = prefs.scrollback;
    fitRef.current?.fit();
  }, [prefs]);

  useEffect(() => {
    if (isActive) {
      try {
        fitRef.current?.fit();
        termRef.current?.focus();
      } catch {
        // ignore
      }
    }
  }, [isActive]);

  const handleCopy = () => {
    const sel = termRef.current?.getSelection();
    if (sel) void navigator.clipboard?.writeText(sel);
  };

  const handlePaste = async () => {
    try {
      const txt = await navigator.clipboard.readText();
      if (txt) sendText(txt);
      termRef.current?.focus();
    } catch {
      setConnErr('Clipboard read blocked by browser permission');
    }
  };

  const specialKeys: Array<{ label: string; seq?: string; toggle?: 'ctrl' | 'alt' }> = [
    { label: 'ESC', seq: '\x1b' },
    { label: 'TAB', seq: '\t' },
    { label: 'CTRL', toggle: 'ctrl' },
    { label: 'ALT', toggle: 'alt' },
    { label: '^C', seq: '\x03' },
    { label: '^D', seq: '\x04' },
    { label: '↑', seq: '\x1b[A' },
    { label: '↓', seq: '\x1b[B' },
    { label: '←', seq: '\x1b[D' },
    { label: '→', seq: '\x1b[C' },
    { label: '/', seq: '/' },
    { label: '|', seq: '|' },
    { label: '-', seq: '-' },
  ];

  return (
    <div className="ops-terminal-wrap" style={{ display: isActive ? 'flex' : 'none' }}>
      <div
        style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          padding: '4px 10px',
          background: '#101620',
          borderBottom: '1px solid var(--border-subtle)',
          fontSize: 12,
          gap: 8,
        }}
      >
        <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
          <span className={`status-dot ${connState === 'connected' ? 'running' : 'detached'}`} />
          <span style={{ color: 'var(--text-secondary)' }}>
            {session.backend} {session.target ? `(${session.target})` : ''} · {connState}
          </span>
          {connErr && <span style={{ color: '#fca5a5' }}>{connErr}</span>}
        </div>
        <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
          <button className="ops-btn" type="button" onClick={() => sendSignal('SIGINT')} title="Send SIGINT">
            SIGINT
          </button>
          <button className="ops-btn" type="button" onClick={() => setShowSearch((s) => !s)} title={`Search (Ctrl+Shift+${prefs.shortcuts?.searchKey || 'F'})`}>
            <Search size={13} />
          </button>
          <button className="ops-btn" type="button" onClick={handleCopy} title="Copy selection">
            <Copy size={13} />
          </button>
          <button className="ops-btn" type="button" onClick={handlePaste} title="Paste">
            <ClipboardPaste size={13} />
          </button>
          {connState !== 'connected' && (
            <button className="ops-btn ops-btn-primary" type="button" onClick={() => setReconnectSeq((n) => n + 1)}>
              <RefreshCw size={13} /> Reconnect
            </button>
          )}
        </div>
      </div>

      {showSearch && (
        <div className="ops-searchbar">
          <input
            className="ops-input"
            style={{ flex: 1 }}
            placeholder="Search terminal scrollback..."
            value={searchQuery}
            onChange={(e) => {
              setSearchQuery(e.target.value);
              if (e.target.value) searchRef.current?.findNext(e.target.value);
            }}
            onKeyDown={(e) => {
              if (e.key === 'Enter') searchRef.current?.findNext(searchQuery);
              if (e.key === 'Escape') setShowSearch(false);
            }}
            autoFocus
          />
          <button className="ops-btn" type="button" onClick={() => searchRef.current?.findPrevious(searchQuery)}>
            Prev
          </button>
          <button className="ops-btn" type="button" onClick={() => searchRef.current?.findNext(searchQuery)}>
            Next
          </button>
          <button className="ops-btn" type="button" onClick={() => setShowSearch(false)}>
            <X size={13} />
          </button>
        </div>
      )}

      <div ref={hostRef} className="ops-xterm-host" />

      {showToolbar && (
        <div className="ops-mobile-keys" role="toolbar" aria-label="Mobile terminal keys">
          {specialKeys.map((k) => {
            const latched = (k.toggle === 'ctrl' && ctrlLatched) || (k.toggle === 'alt' && altLatched);
            return (
              <button
                key={k.label}
                type="button"
                className={`ops-key-btn ${latched ? 'latched' : ''}`}
                onPointerDown={(e) => e.preventDefault()}
                onClick={() => {
                  if (k.toggle === 'ctrl') {
                    setCtrlLatched((v) => !v);
                  } else if (k.toggle === 'alt') {
                    setAltLatched((v) => !v);
                  } else if (k.seq) {
                    sendInputBytes(new TextEncoder().encode(k.seq));
                  }
                  termRef.current?.focus();
                }}
              >
                {k.label}
              </button>
            );
          })}
          <button
            type="button"
            className="ops-key-btn"
            onPointerDown={(e) => e.preventDefault()}
            onClick={() => void handlePaste()}
          >
            PASTE
          </button>
        </div>
      )}
    </div>
  );
};
