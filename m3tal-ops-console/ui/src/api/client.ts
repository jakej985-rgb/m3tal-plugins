import type {
  AuthContextInfo,
  DockerContainer,
  HealthReport,
  KnownHostEntry,
  SessionSummary,
  SSHKeyMeta,
  SSHProfile,
  WorkspaceListResult,
  WorkspaceProfile,
  AuditEvent,
} from '../types';

export class OpsAPIClient {
  private baseURL: string;
  private token: string = '';

  constructor(baseURL = '') {
    this.baseURL = baseURL.replace(/\/+$/, '');
  }

  setConnection(baseURL: string, token: string) {
    this.baseURL = normalizeBackendURL(baseURL);
    this.token = token;
  }

  getBaseURL(): string {
    return this.baseURL;
  }

  hasToken(): boolean {
    return this.token !== '';
  }

  /**
   * Requests a short-lived single-use bootstrap ticket from M3tal Core's
   * authenticated plugin action API, then exchanges it for an Ops Console session.
   */
  async bootstrapFromCore(customBase?: string): Promise<AuthContextInfo> {
    const coreRes = await fetch('/api/v2/plugins/ops-console/action', {
      method: 'POST',
      credentials: 'include',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        action: 'issue_session_ticket',
        args: { subject: 'core-operator', role: 'admin' },
      }),
    });
    if (!coreRes.ok) {
      throw new Error(`Core ticket request failed (${coreRes.status})`);
    }
    const coreJson = await coreRes.json();
    const payload = coreJson?.data?.payload || coreJson?.payload;
    if (!payload?.ticket) {
      throw new Error(coreJson?.data?.error || 'Core did not return a bootstrap ticket');
    }
    const fallbackBase =
      typeof window !== 'undefined' && (window.location.protocol === 'http:' || window.location.protocol === 'https:')
        ? window.location.origin
        : 'http://127.0.0.1:7685';
    const targetBase = normalizeBackendURL(customBase || payload.api_base || fallbackBase);
    return this.exchangeTicket(targetBase, payload.ticket);
  }

  async exchangeTicket(baseURL: string, ticket: string): Promise<AuthContextInfo> {
    const cleanBase = normalizeBackendURL(baseURL);
    const ex = await fetch(`${cleanBase}/api/v1/auth/exchange`, {
      method: 'POST',
      credentials: 'include',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ ticket }),
    });
    const exData = await ex.json();
    if (!ex.ok) {
      throw new Error(exData?.error?.message || `Ticket exchange failed (${ex.status})`);
    }
    this.baseURL = cleanBase;
    this.token = exData.token || '';
    return this.getMe();
  }

  private async request<T>(method: string, path: string, body?: unknown): Promise<T> {
    const headers: Record<string, string> = {};
    if (this.token) {
      headers['Authorization'] = `Bearer ${this.token}`;
    }
    if (body !== undefined) {
      headers['Content-Type'] = 'application/json';
    }
    const res = await fetch(`${this.baseURL}${path}`, {
      method,
      credentials: 'include',
      headers,
      body: body !== undefined ? JSON.stringify(body) : undefined,
    });
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      throw new Error(data?.error?.message || `HTTP ${res.status}`);
    }
    return data as T;
  }

  getMe() {
    return this.request<AuthContextInfo>('GET', '/api/v1/auth/me');
  }

  async issueWSNonce(): Promise<string> {
    const res = await this.request<{ ws_nonce: string }>('POST', '/api/v1/auth/ws-nonce');
    return res.ws_nonce;
  }

  buildTerminalWSURL(sessionID: string): string {
    const wsBase = this.baseURL.replace(/^http:/i, 'ws:').replace(/^https:/i, 'wss:');
    return `${wsBase}/api/v1/ws/terminal?session_id=${encodeURIComponent(sessionID)}`;
  }

  async listSessions(): Promise<SessionSummary[]> {
    const res = await this.request<{ sessions: SessionSummary[] }>('GET', '/api/v1/sessions');
    return res.sessions || [];
  }

  createSession(payload: {
    title?: string;
    backend?: string;
    cols: number;
    rows: number;
    workspace_ids?: string[];
    ssh_profile_id?: string;
    docker_container_id?: string;
  }) {
    return this.request<{ session: SessionSummary; ws_nonce: string }>('POST', '/api/v1/sessions', {
      Title: payload.title,
      Backend: payload.backend,
      Cols: payload.cols,
      Rows: payload.rows,
      WorkspaceIDs: payload.workspace_ids,
      SSHProfileID: payload.ssh_profile_id,
      DockerContainerID: payload.docker_container_id,
    });
  }

  renameSession(id: string, title: string) {
    return this.request<SessionSummary>('POST', `/api/v1/sessions/${encodeURIComponent(id)}/rename`, { title });
  }

  closeSession(id: string) {
    return this.request<{ closed: boolean }>('DELETE', `/api/v1/sessions/${encodeURIComponent(id)}`);
  }

  // Workspaces
  async listWorkspaces(): Promise<WorkspaceProfile[]> {
    const res = await this.request<{ workspaces: WorkspaceProfile[] }>('GET', '/api/v1/workspaces');
    return res.workspaces || [];
  }

  listWorkspaceDir(id: string, path = '', filter = '') {
    const q = new URLSearchParams({ path, filter }).toString();
    return this.request<WorkspaceListResult>('GET', `/api/v1/workspaces/${encodeURIComponent(id)}/list?${q}`);
  }

  readWorkspaceFile(id: string, path: string) {
    const q = new URLSearchParams({ path }).toString();
    return this.request<{ content: string; mode: 'ro' | 'rw'; size: number }>('GET', `/api/v1/workspaces/${encodeURIComponent(id)}/file?${q}`);
  }

  writeWorkspaceFile(id: string, path: string, content: string) {
    return this.request<{ saved: boolean }>('PUT', `/api/v1/workspaces/${encodeURIComponent(id)}/file`, { path, content });
  }

  async downloadWorkspaceFile(id: string, path: string, filename: string) {
    const q = new URLSearchParams({ path }).toString();
    const res = await fetch(`${this.baseURL}/api/v1/workspaces/${encodeURIComponent(id)}/download?${q}`, {
      credentials: 'include',
      headers: this.token ? { Authorization: `Bearer ${this.token}` } : {},
    });
    if (!res.ok) throw new Error(`Download failed (${res.status})`);
    const blob = await res.blob();
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = filename;
    a.click();
    URL.revokeObjectURL(url);
  }

  uploadWorkspaceFile(id: string, dir: string, file: File, onProgress: (pct: number) => void): { promise: Promise<void>; abort: () => void } {
    const xhr = new XMLHttpRequest();
    const promise = new Promise<void>((resolve, reject) => {
      const form = new FormData();
      form.append('dir', dir);
      form.append('file', file);
      xhr.open('POST', `${this.baseURL}/api/v1/workspaces/${encodeURIComponent(id)}/upload`);
      xhr.withCredentials = true;
      if (this.token) {
        xhr.setRequestHeader('Authorization', `Bearer ${this.token}`);
      }
      xhr.upload.onprogress = (ev) => {
        if (ev.lengthComputable) onProgress(Math.round((ev.loaded / ev.total) * 100));
      };
      xhr.onload = () => {
        if (xhr.status >= 200 && xhr.status < 300) {
          resolve();
        } else {
          try {
            const parsed = JSON.parse(xhr.responseText);
            reject(new Error(parsed?.error?.message || `Upload failed (${xhr.status})`));
          } catch {
            reject(new Error(`Upload failed (${xhr.status})`));
          }
        }
      };
      xhr.onerror = () => reject(new Error('Network error during upload'));
      xhr.onabort = () => reject(new Error('Upload cancelled'));
      xhr.send(form);
    });
    return { promise, abort: () => xhr.abort() };
  }

  // SSH
  async listSSHProfiles(): Promise<SSHProfile[]> {
    const res = await this.request<{ profiles: SSHProfile[] }>('GET', '/api/v1/ssh/profiles');
    return res.profiles || [];
  }
  upsertSSHProfile(p: Partial<SSHProfile>) {
    return this.request<SSHProfile>('POST', '/api/v1/ssh/profiles', p);
  }
  deleteSSHProfile(id: string) {
    return this.request('DELETE', `/api/v1/ssh/profiles/${encodeURIComponent(id)}`);
  }
  async listSSHKeys(): Promise<SSHKeyMeta[]> {
    const res = await this.request<{ keys: SSHKeyMeta[] }>('GET', '/api/v1/ssh/keys');
    return res.keys || [];
  }
  generateSSHKey(name: string) {
    return this.request<SSHKeyMeta>('POST', '/api/v1/ssh/keys/generate', { name });
  }
  importSSHKey(name: string, private_pem: string, passphrase: string) {
    return this.request<SSHKeyMeta>('POST', '/api/v1/ssh/keys/import', { name, private_pem, passphrase });
  }
  rotateSSHKey(id: string) {
    return this.request<SSHKeyMeta>('POST', `/api/v1/ssh/keys/${encodeURIComponent(id)}/rotate`);
  }
  revokeSSHKey(id: string) {
    return this.request('DELETE', `/api/v1/ssh/keys/${encodeURIComponent(id)}`);
  }
  async listKnownHosts(): Promise<KnownHostEntry[]> {
    const res = await this.request<{ known_hosts: KnownHostEntry[] }>('GET', '/api/v1/ssh/known-hosts');
    return res.known_hosts || [];
  }
  approveHostKey(host_port: string, public_key: string) {
    return this.request<KnownHostEntry>('POST', '/api/v1/ssh/known-hosts', { host_port, public_key });
  }
  deleteKnownHost(host_port: string) {
    const q = new URLSearchParams({ host_port }).toString();
    return this.request<{ deleted: boolean }>('DELETE', `/api/v1/ssh/known-hosts?${q}`);
  }

  // Docker
  async listDockerContainers(): Promise<DockerContainer[]> {
    const res = await this.request<{ containers: DockerContainer[] }>('GET', '/api/v1/docker/containers');
    return res.containers || [];
  }
  inspectDockerContainer(id: string) {
    return this.request<Record<string, unknown>>('GET', `/api/v1/docker/containers/${encodeURIComponent(id)}`);
  }
  getDockerLogs(id: string, tail = 200) {
    return this.request<{ logs: string }>('GET', `/api/v1/docker/containers/${encodeURIComponent(id)}/logs?tail=${tail}`);
  }
  dockerLifecycle(id: string, action: 'start' | 'stop' | 'restart', confirm: boolean) {
    return this.request('POST', `/api/v1/docker/containers/${encodeURIComponent(id)}/${action}`, { confirm });
  }

  // Health & Audit
  getHealth() {
    return this.request<HealthReport>('GET', '/api/v1/health');
  }
  async getAuditEvents(): Promise<AuditEvent[]> {
    const res = await this.request<{ events: AuditEvent[] }>('GET', '/api/v1/audit?limit=100');
    return res.events || [];
  }
}

function normalizeBackendURL(raw: string): string {
  const trimmed = raw.trim().replace(/\/+$/, '');
  try {
    const u = new URL(trimmed);
    const pageHost = window.location.hostname;
    if ((u.hostname === '0.0.0.0' || u.hostname === '127.0.0.1') && pageHost && pageHost !== 'localhost' && pageHost !== '127.0.0.1') {
      u.hostname = pageHost;
    }
    return u.toString().replace(/\/+$/, '');
  } catch {
    return trimmed;
  }
}
