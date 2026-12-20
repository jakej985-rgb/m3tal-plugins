import React, { useEffect, useRef, useState } from 'react';
import { Download, FileText, Folder, RefreshCw, Save, Terminal as TermIcon, Upload, X } from 'lucide-react';
import { OpsAPIClient } from '../api/client';
import type { FileEntry, WorkspaceListResult, WorkspaceProfile } from '../types';

interface WorkspacePanelProps {
  client: OpsAPIClient;
  onOpenTerminalWithWorkspace: (wsId: string) => void;
}

export const WorkspacePanel: React.FC<WorkspacePanelProps> = ({ client, onOpenTerminalWithWorkspace }) => {
  const [profiles, setProfiles] = useState<WorkspaceProfile[]>([]);
  const [selectedID, setSelectedID] = useState('');
  const [currentPath, setCurrentPath] = useState('');
  const [filter, setFilter] = useState('');
  const [listing, setListing] = useState<WorkspaceListResult | null>(null);
  const [err, setErr] = useState('');

  const [openFilePath, setOpenFilePath] = useState('');
  const [fileMode, setFileMode] = useState<'ro' | 'rw'>('ro');
  const [fileContent, setFileContent] = useState('');
  const [originalContent, setOriginalContent] = useState('');
  const [saving, setSaving] = useState(false);

  const [uploadPct, setUploadPct] = useState<number | null>(null);
  const [showNewFile, setShowNewFile] = useState(false);
  const [newFileName, setNewFileName] = useState('');
  const abortUploadRef = useRef<(() => void) | null>(null);

  const loadProfiles = async () => {
    setErr('');
    try {
      const list = await client.listWorkspaces();
      setProfiles(list);
      if (list.length > 0 && !selectedID) {
        setSelectedID(list[0].id);
      }
    } catch (e) {
      setErr(e instanceof Error ? e.message : 'Failed to load workspaces');
    }
  };

  useEffect(() => {
    void loadProfiles();
  }, []);

  const loadDir = async (wsID: string, path: string, flt = filter) => {
    if (!wsID) return;
    setErr('');
    try {
      const res = await client.listWorkspaceDir(wsID, path, flt);
      setListing(res);
      setCurrentPath(res.current_path);
    } catch (e) {
      setErr(e instanceof Error ? e.message : 'Failed to list directory');
    }
  };

  useEffect(() => {
    if (selectedID) void loadDir(selectedID, '', '');
  }, [selectedID]);

  const openEntry = async (entry: FileEntry) => {
    if (entry.is_dir) {
      await loadDir(selectedID, entry.path);
      return;
    }
    setErr('');
    try {
      const fc = await client.readWorkspaceFile(selectedID, entry.path);
      setOpenFilePath(entry.path);
      setFileMode(fc.mode);
      setFileContent(fc.content);
      setOriginalContent(fc.content);
    } catch (e) {
      setErr(e instanceof Error ? e.message : 'Failed to read file');
    }
  };

  const handleSave = async () => {
    if (!openFilePath) return;
    setSaving(true);
    setErr('');
    try {
      await client.writeWorkspaceFile(selectedID, openFilePath, fileContent);
      setOriginalContent(fileContent);
      await loadDir(selectedID, currentPath);
    } catch (e) {
      setErr(e instanceof Error ? e.message : 'Failed to save file');
    } finally {
      setSaving(false);
    }
  };

  const handleUpload = async (ev: React.ChangeEvent<HTMLInputElement>) => {
    const file = ev.target.files?.[0];
    ev.target.value = '';
    if (!file || !selectedID) return;
    setErr('');
    setUploadPct(0);
    const task = client.uploadWorkspaceFile(selectedID, currentPath, file, setUploadPct);
    abortUploadRef.current = task.abort;
    try {
      await task.promise;
      await loadDir(selectedID, currentPath);
    } catch (e) {
      setErr(e instanceof Error ? e.message : 'Upload failed');
    } finally {
      abortUploadRef.current = null;
      setUploadPct(null);
    }
  };

  const dirty = openFilePath !== '' && fileContent !== originalContent;
  const activeProfile = profiles.find((p) => p.id === selectedID);

  return (
    <div className="ops-panel">
      <div className="ops-card" style={{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', justifyContent: 'space-between', gap: 10 }}>
        <div>
          <strong style={{ fontSize: 15 }}>Allowlisted Workspaces</strong>
          <div style={{ color: 'var(--text-secondary)', fontSize: 12 }}>
            Default deny: zero host directories are mounted unless explicitly configured.
          </div>
        </div>
        {profiles.length > 0 && (
          <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
            <select className="ops-select" value={selectedID} onChange={(e) => setSelectedID(e.target.value)}>
              {profiles.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name} ({p.mode.toUpperCase()})
                </option>
              ))}
            </select>
            <button className="ops-btn ops-btn-primary" type="button" onClick={() => onOpenTerminalWithWorkspace(selectedID)}>
              <TermIcon size={14} /> Open Sandbox Shell
            </button>
          </div>
        )}
      </div>

      {err && (
        <div className="ops-card" style={{ borderColor: 'rgba(239,68,68,0.5)', color: '#fca5a5' }}>
          {err}
        </div>
      )}

      {profiles.length === 0 ? (
        <div className="ops-card" style={{ color: 'var(--text-secondary)' }}>
          No workspace profiles are configured. Add explicit entries to <code>workspaces</code> in Ops Console configuration to enable workspace browsing and mounts.
        </div>
      ) : (
        <div className="ops-grid" style={{ alignItems: 'start' }}>
          <div className="ops-card" style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
              <button className="ops-btn" type="button" onClick={() => void loadDir(selectedID, '')}>
                /
              </button>
              {(listing?.breadcrumbs || []).map((seg, idx, arr) => {
                const subPath = arr.slice(0, idx + 1).join('/');
                return (
                  <button key={subPath} className="ops-btn" type="button" onClick={() => void loadDir(selectedID, subPath)}>
                    {seg}
                  </button>
                );
              })}
              <input
                className="ops-input"
                style={{ flex: 1, minWidth: 120 }}
                placeholder="Filter files..."
                value={filter}
                onChange={(e) => {
                  setFilter(e.target.value);
                  void loadDir(selectedID, currentPath, e.target.value);
                }}
              />
              <button className="ops-btn" type="button" onClick={() => void loadDir(selectedID, currentPath)}>
                <RefreshCw size={13} />
              </button>
              {activeProfile?.mode === 'rw' && (
                <>
                  <button
                    className="ops-btn"
                    type="button"
                    onClick={() => {
                      setNewFileName('');
                      setShowNewFile(true);
                    }}
                  >
                    + New File
                  </button>
                  <label className="ops-btn" style={{ cursor: 'pointer' }}>
                    <Upload size={13} /> Upload
                    <input type="file" style={{ display: 'none' }} onChange={handleUpload} />
                  </label>
                </>
              )}
            </div>

            {uploadPct !== null && (
              <div style={{ display: 'flex', alignItems: 'center', gap: 8, fontSize: 12 }}>
                <span>Uploading: {uploadPct}%</span>
                <button className="ops-btn ops-btn-danger" type="button" onClick={() => abortUploadRef.current?.()}>
                  <X size={12} /> Cancel
                </button>
              </div>
            )}

            <table className="ops-table">
              <thead>
                <tr>
                  <th>Name</th>
                  <th>Size</th>
                  <th>Actions</th>
                </tr>
              </thead>
              <tbody>
                {(listing?.entries || []).map((entry) => (
                  <tr key={entry.path}>
                    <td>
                      <button
                        type="button"
                        onClick={() => void openEntry(entry)}
                        style={{
                          background: 'none',
                          border: 'none',
                          color: entry.is_dir ? 'var(--accent)' : 'var(--text-primary)',
                          display: 'inline-flex',
                          alignItems: 'center',
                          gap: 6,
                          cursor: 'pointer',
                          padding: 0,
                          fontWeight: entry.is_dir ? 600 : 400,
                        }}
                      >
                        {entry.is_dir ? <Folder size={14} /> : <FileText size={14} />}
                        {entry.name}
                      </button>
                    </td>
                    <td style={{ color: 'var(--text-secondary)' }}>{entry.is_dir ? '-' : `${entry.size} B`}</td>
                    <td>
                      {!entry.is_dir && (
                        <button
                          className="ops-btn"
                          type="button"
                          onClick={async () => {
                            setErr('');
                            try {
                              await client.downloadWorkspaceFile(selectedID, entry.path, entry.name);
                            } catch (e) {
                              setErr(e instanceof Error ? e.message : 'Download failed');
                            }
                          }}
                        >
                          <Download size={12} />
                        </button>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>

          {openFilePath && (
            <div className="ops-card" style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
              <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 8 }}>
                <div style={{ fontSize: 13, fontWeight: 600 }}>
                  {openFilePath} {dirty ? <span style={{ color: 'var(--warn)' }}>(unsaved)</span> : null}
                  {fileMode === 'ro' && <span style={{ color: 'var(--text-muted)', marginLeft: 8 }}>[Read-Only]</span>}
                </div>
                <div style={{ display: 'flex', gap: 6 }}>
                  {fileMode === 'rw' && (
                    <button className="ops-btn ops-btn-primary" type="button" disabled={!dirty || saving} onClick={() => void handleSave()}>
                      <Save size={13} /> {saving ? 'Saving...' : 'Save'}
                    </button>
                  )}
                  <button className="ops-btn" type="button" onClick={() => setOpenFilePath('')}>
                    <X size={13} />
                  </button>
                </div>
              </div>
              <textarea
                className="ops-textarea"
                rows={18}
                readOnly={fileMode !== 'rw'}
                value={fileContent}
                onChange={(e) => setFileContent(e.target.value)}
                style={{ fontFamily: 'ui-monospace, monospace', fontSize: 12, resize: 'vertical' }}
              />
            </div>
          )}
        </div>
      )}

      {showNewFile && (
        <div className="ops-modal-backdrop" onClick={() => setShowNewFile(false)}>
          <form
            className="ops-modal"
            onClick={(e) => e.stopPropagation()}
            onSubmit={(e) => {
              e.preventDefault();
              const trimmed = newFileName.trim();
              if (!trimmed || trimmed.includes('/') || trimmed.includes('\\')) {
                setErr('Filename must not be empty or contain slashes');
                return;
              }
              const rel = currentPath ? `${currentPath}/${trimmed}` : trimmed;
              setOpenFilePath(rel);
              setFileMode('rw');
              setFileContent('');
              setOriginalContent('');
              setShowNewFile(false);
            }}
          >
            <strong>New File</strong>
            <input
              className="ops-input"
              placeholder="filename.txt"
              value={newFileName}
              onChange={(e) => setNewFileName(e.target.value)}
              autoFocus
            />
            <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
              <button className="ops-btn" type="button" onClick={() => setShowNewFile(false)}>Cancel</button>
              <button className="ops-btn ops-btn-primary" type="submit">Create</button>
            </div>
          </form>
        </div>
      )}
    </div>
  );
};
