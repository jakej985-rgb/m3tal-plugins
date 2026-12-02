import React, { useEffect, useState } from 'react';
import { KeyRound, Plus, RefreshCw, ShieldCheck, Terminal as TermIcon, Trash2 } from 'lucide-react';
import { OpsAPIClient } from '../api/client';
import type { KnownHostEntry, SSHKeyMeta, SSHProfile } from '../types';

interface SSHPanelProps {
  client: OpsAPIClient;
  sshEnabled: boolean;
  onConnectSSH: (profile: SSHProfile) => void;
}

export const SSHPanel: React.FC<SSHPanelProps> = ({ client, sshEnabled, onConnectSSH }) => {
  const [profiles, setProfiles] = useState<SSHProfile[]>([]);
  const [keys, setKeys] = useState<SSHKeyMeta[]>([]);
  const [knownHosts, setKnownHosts] = useState<KnownHostEntry[]>([]);
  const [err, setErr] = useState('');

  const [newKeyName, setNewKeyName] = useState('');
  const [importKeyName, setImportKeyName] = useState('');
  const [importKeyPEM, setImportKeyPEM] = useState('');
  const [importKeyPass, setImportKeyPass] = useState('');
  const [hostPort, setHostPort] = useState('');
  const [hostPubKey, setHostPubKey] = useState('');

  const [profName, setProfName] = useState('');
  const [profHost, setProfHost] = useState('');
  const [profPort, setProfPort] = useState(22);
  const [profUser, setProfUser] = useState('ops');
  const [profAuthMode, setProfAuthMode] = useState<'key' | 'agent'>('key');
  const [profKeyID, setProfKeyID] = useState('');

  const refresh = async () => {
    if (!sshEnabled) return;
    setErr('');
    try {
      const [p, k, kh] = await Promise.all([
        client.listSSHProfiles(),
        client.listSSHKeys(),
        client.listKnownHosts(),
      ]);
      setProfiles(p);
      setKeys(k);
      setKnownHosts(kh);
      if (k.length > 0 && !profKeyID) setProfKeyID(k[0].id);
    } catch (e) {
      setErr(e instanceof Error ? e.message : 'Failed to load SSH state');
    }
  };

  useEffect(() => {
    void refresh();
  }, [sshEnabled]);

  if (!sshEnabled) {
    return (
      <div className="ops-panel">
        <div className="ops-card">
          <strong>SSH Host Access is Disabled</strong>
          <p style={{ color: 'var(--text-secondary)', marginBottom: 0 }}>
            By default-deny policy, host SSH access stays off until <code>ssh_enabled</code> is explicitly enabled in Ops Console settings.
          </p>
        </div>
      </div>
    );
  }

  return (
    <div className="ops-panel">
      {err && <div className="ops-card" style={{ borderColor: 'rgba(239,68,68,0.5)', color: '#fca5a5' }}>{err}</div>}

      <div className="ops-card">
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 10 }}>
          <strong>SSH Connection Profiles</strong>
          <button className="ops-btn" type="button" onClick={() => void refresh()}>
            <RefreshCw size={13} />
          </button>
        </div>
        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 8, marginBottom: 12 }}>
          <input className="ops-input" placeholder="Profile Name" value={profName} onChange={(e) => setProfName(e.target.value)} />
          <input className="ops-input" placeholder="Host / IP" value={profHost} onChange={(e) => setProfHost(e.target.value)} />
          <input className="ops-input" style={{ width: 80 }} type="number" value={profPort} onChange={(e) => setProfPort(Number(e.target.value))} />
          <input className="ops-input" style={{ width: 110 }} placeholder="Username" value={profUser} onChange={(e) => setProfUser(e.target.value)} />
          <select className="ops-select" value={profAuthMode} onChange={(e) => setProfAuthMode(e.target.value as 'key' | 'agent')}>
            <option value="key">Keystore Key</option>
            <option value="agent">SSH Agent</option>
          </select>
          {profAuthMode === 'key' && (
            <select className="ops-select" value={profKeyID} onChange={(e) => setProfKeyID(e.target.value)}>
              <option value="">Select Key...</option>
              {keys.filter((k) => !k.revoked).map((k) => (
                <option key={k.id} value={k.id}>{k.name}</option>
              ))}
            </select>
          )}
          <button
            className="ops-btn ops-btn-primary"
            type="button"
            onClick={async () => {
              try {
                await client.upsertSSHProfile({
                  name: profName,
                  host: profHost,
                  port: profPort,
                  username: profUser,
                  auth_mode: profAuthMode,
                  key_id: profAuthMode === 'key' ? profKeyID : undefined,
                  enabled: true,
                });
                setProfName('');
                setProfHost('');
                await refresh();
              } catch (e) {
                setErr(e instanceof Error ? e.message : 'Failed to save profile');
              }
            }}
          >
            <Plus size={13} /> Add Profile
          </button>
        </div>

        <table className="ops-table">
          <thead>
            <tr><th>Name</th><th>Target</th><th>Auth</th><th>Actions</th></tr>
          </thead>
          <tbody>
            {profiles.map((p) => (
              <tr key={p.id}>
                <td>{p.name}</td>
                <td><code>{p.username}@{p.host}:{p.port}</code></td>
                <td>{p.auth_mode}</td>
                <td style={{ display: 'flex', gap: 6 }}>
                  <button className="ops-btn ops-btn-primary" type="button" onClick={() => onConnectSSH(p)}>
                    <TermIcon size={12} /> Connect
                  </button>
                  <button className="ops-btn ops-btn-danger" type="button" onClick={() => void client.deleteSSHProfile(p.id).then(refresh)}>
                    <Trash2 size={12} />
                  </button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      <div className="ops-grid">
        <div className="ops-card">
          <strong>Encrypted SSH Keys (AES-256-GCM)</strong>
          <div style={{ display: 'flex', gap: 8, margin: '10px 0' }}>
            <input className="ops-input" style={{ flex: 1 }} placeholder="New Ed25519 key name..." value={newKeyName} onChange={(e) => setNewKeyName(e.target.value)} />
            <button
              className="ops-btn ops-btn-primary"
              type="button"
              onClick={async () => {
                if (!newKeyName.trim()) return;
                try {
                  await client.generateSSHKey(newKeyName.trim());
                  setNewKeyName('');
                  await refresh();
                } catch (e) {
                  setErr(e instanceof Error ? e.message : 'Key generation failed');
                }
              }}
            >
              <KeyRound size={13} /> Generate Ed25519
            </button>
          </div>
          <details style={{ marginBottom: 10 }}>
            <summary style={{ cursor: 'pointer', fontSize: 12, color: 'var(--text-secondary)' }}>Import Existing Private Key</summary>
            <div style={{ display: 'flex', flexDirection: 'column', gap: 6, marginTop: 8 }}>
              <input className="ops-input" placeholder="Key name" value={importKeyName} onChange={(e) => setImportKeyName(e.target.value)} />
              <textarea className="ops-textarea" rows={3} placeholder="Paste OpenSSH/PEM private key (never stored in browser)" value={importKeyPEM} onChange={(e) => setImportKeyPEM(e.target.value)} />
              <input className="ops-input" type="password" placeholder="Passphrase (optional)" value={importKeyPass} onChange={(e) => setImportKeyPass(e.target.value)} />
              <button
                className="ops-btn"
                type="button"
                onClick={async () => {
                  try {
                    await client.importSSHKey(importKeyName.trim(), importKeyPEM, importKeyPass);
                    setImportKeyName('');
                    setImportKeyPEM('');
                    setImportKeyPass('');
                    await refresh();
                  } catch (e) {
                    setErr(e instanceof Error ? e.message : 'Key import failed');
                  }
                }}
              >
                Import & Encrypt Key
              </button>
            </div>
          </details>
          <table className="ops-table">
            <thead>
              <tr><th>Name</th><th>Fingerprint</th><th>Status</th><th>Actions</th></tr>
            </thead>
            <tbody>
              {keys.map((k) => (
                <tr key={k.id}>
                  <td>{k.name}</td>
                  <td><code style={{ fontSize: 11 }}>{k.fingerprint}</code></td>
                  <td>{k.revoked ? 'Revoked' : 'Active'}</td>
                  <td style={{ display: 'flex', gap: 6 }}>
                    {!k.revoked && (
                      <>
                        <button className="ops-btn" type="button" onClick={() => void client.rotateSSHKey(k.id).then(refresh)}>Rotate</button>
                        <button className="ops-btn ops-btn-danger" type="button" onClick={() => void client.revokeSSHKey(k.id).then(refresh)}>Revoke</button>
                      </>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>

        <div className="ops-card">
          <strong>Pinned Host Keys (Strict known_hosts)</strong>
          <div style={{ display: 'flex', flexDirection: 'column', gap: 8, margin: '10px 0' }}>
            <input className="ops-input" placeholder="host:22 (e.g. 192.168.1.10:22)" value={hostPort} onChange={(e) => setHostPort(e.target.value)} />
            <input className="ops-input" placeholder="ssh-ed25519 AAAA..." value={hostPubKey} onChange={(e) => setHostPubKey(e.target.value)} />
            <button
              className="ops-btn ops-btn-primary"
              type="button"
              onClick={async () => {
                try {
                  await client.approveHostKey(hostPort, hostPubKey);
                  setHostPort('');
                  setHostPubKey('');
                  await refresh();
                } catch (e) {
                  setErr(e instanceof Error ? e.message : 'Failed to pin host key');
                }
              }}
            >
              <ShieldCheck size={13} /> Pin Host Key
            </button>
          </div>
          <table className="ops-table">
            <thead><tr><th>Host</th><th>Algorithm</th><th>Fingerprint</th><th></th></tr></thead>
            <tbody>
              {knownHosts.map((kh) => (
                <tr key={kh.host_port}>
                  <td><code>{kh.host_port}</code></td>
                  <td>{kh.algorithm}</td>
                  <td><code style={{ fontSize: 11 }}>{kh.fingerprint}</code></td>
                  <td>
                    <button className="ops-btn ops-btn-danger" type="button" onClick={() => void client.deleteKnownHost(kh.host_port).then(refresh)}>
                      <Trash2 size={12} />
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>
    </div>
  );
};
