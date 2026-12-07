import { useEffect, useRef, useState } from 'react';
import type { API } from './types';
import { useT } from './i18n';
import { useFormat } from './i18n/format';

interface Account { configured: boolean; connected: boolean; name: string; status: string; reason: string }
interface Message { id: string; title: string; url: string; body: string; state: string; reason: string; created_ms: number; expires_ms: number }
interface Messages { items: Message[]; paused: boolean; reason: string }
export function Messaging({ api, watchID }: { api: API; watchID?: string }) {
  const all = useT();
  const t = all.messaging;
  const { time } = useFormat();
  const [account, setAccount] = useState<Account | null>(null);
  const [messages, setMessages] = useState<Messages | null>(null);
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState('');
  const [error, setError] = useState('');
  const [older, setOlder] = useState(false);
  const [disconnecting, setDisconnecting] = useState(false);
  const disconnectDialog = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    if (disconnecting) disconnectDialog.current?.showModal();
    else if (disconnectDialog.current?.open) disconnectDialog.current.close();
  }, [disconnecting]);
  const path = '/api/messages' + (watchID ? '?watch_id=' + encodeURIComponent(watchID) : '');
  async function refresh() {
    const [a, m] = await Promise.all([api<Account>('/api/marktplaats/account'), api<Messages>(path)]);
    setAccount(a); setMessages(m); setOlder(m.items.length === 50);
  }
  useEffect(() => { let active = true; void Promise.all([api<Account>('/api/marktplaats/account'), api<Messages>(path)]).then(([a,m]) => { if (active) { setAccount(a); setMessages(m); setOlder(m.items.length === 50); } }).catch(e => { if (active) setError(e instanceof Error ? e.message : t.loadError); }); return () => { active = false; }; }, [api, path]);
  async function run(action: () => Promise<void>) { if (busy) return; setBusy(true); setError(''); setNotice(''); try { await action(); } catch (e) { setError(e instanceof Error ? e.message : all.common.somethingWrong); } finally { setBusy(false); } }
  return <section className="messaging" aria-label={t.label} aria-busy={busy}>
    <div className="section-heading"><h3>{t.accountTitle}</h3><p>{account?.name || t.connectHint}</p></div>
    <p className="field-note">{account ? !account.configured ? t.account.notConfigured : account.status === 'connected' ? t.account.connected : account.status === 'refresh_required' ? t.account.refresh : account.status === 'reconnect_required' ? t.account.reconnect : t.account.ready : t.account.loading}</p>
    <div className="button-group">
      <button type="button" className="secondary" disabled={busy || !account?.configured} onClick={() => void run(async () => { const result = await api<{url:string}>('/api/marktplaats/connect','POST',{}); window.location.assign(result.url); })}>{account?.connected || account?.name ? t.reconnect : t.connect}</button>
      {account?.status === 'refresh_required' && <button type="button" className="secondary" disabled={busy} onClick={() => void run(async () => { await api('/api/marktplaats/refresh','POST',{}); await refresh(); setNotice(t.refreshed); })}>{t.refreshAuth}</button>}
      {!!account?.name && <button type="button" className="secondary" disabled={busy} onClick={() => setDisconnecting(true)}>{t.disconnectAccount}</button>}
    </div>
    {!account?.configured && <details><summary>{t.setupTitle}</summary><p className="field-note">{t.setupText}</p></details>}
    <div className="section-heading"><h3>{t.draftsTitle}</h3><p>{t.draftsIntro}</p></div>
    <div className="button-group">
      <button type="button" className="secondary" disabled={busy} onClick={() => void run(refresh)}>{t.refreshMessages}</button>
      <button type="button" className="secondary" disabled={busy || !messages} onClick={() => void run(async () => { await api('/api/messages/pause','POST',{paused:!messages?.paused}); await refresh(); })}>{messages?.paused ? t.resume : t.pause}</button>
    </div>
    {messages?.paused && <p className="field-note" role="status">{t.paused}</p>}
    {error && <p role="alert" className="field-error">{error}</p>}
    {notice && <p role="status">{notice}</p>}
    {messages?.items.length === 0 && <p className="field-note">{t.empty}</p>}
    <ul className="message-list">{messages?.items.map(m => <li key={m.id}>
      <div className="message-title"><h4><a href={m.url} target="_blank" rel="noreferrer">{m.title}</a></h4><span className="badge">{m.state === 'draft' && m.expires_ms <= Date.now() ? t.states.expired : m.state === 'draft' ? t.states.draft : m.state === 'cancelled' ? t.states.cancelled : t.states.expired}</span></div>
      <p className="message-body">{m.body}</p><p className="field-note">{t.dates(time(m.created_ms), time(m.expires_ms))}{m.reason ? ' · ' + m.reason : ''}</p>
      {m.state === 'draft' && m.expires_ms > Date.now() && <div className="button-group"><button type="button" className="secondary" disabled={busy} onClick={() => void run(async () => { await navigator.clipboard.writeText(m.body); setNotice(t.copied); })}>{t.copy}</button><a href={m.url} target="_blank" rel="noreferrer">{t.openListing}</a><button type="button" className="quiet-button" disabled={busy} onClick={() => void run(async () => { await api('/api/messages/'+m.id+'/cancel','POST',{}); await refresh(); setNotice(t.cancelled); })}>{t.cancelDraft}</button></div>}
    </li>)}</ul>
    {older && <button type="button" className="secondary" disabled={busy} onClick={() => void run(async () => { const last = messages?.items.at(-1); if (!last) return; const more = await api<Messages>(path + (watchID ? '&' : '?') + 'before=' + last.id); setMessages(previous => previous ? {...more, items:[...previous.items,...more.items]} : more); setOlder(more.items.length === 50); })}>{t.loadOlder}</button>}
    <dialog ref={disconnectDialog} aria-labelledby="disconnect-title" aria-describedby="disconnect-description" onCancel={() => setDisconnecting(false)}>
      <h2 id="disconnect-title">{t.dialogTitle}</h2><p id="disconnect-description">{t.dialogText}</p>
      <div className="button-group"><button type="button" className="primary" autoFocus onClick={() => setDisconnecting(false)}>{t.keep}</button><button type="button" className="secondary" disabled={busy} onClick={() => { setDisconnecting(false); void run(async () => { await api('/api/marktplaats/disconnect','POST',{}); await refresh(); setNotice(t.disconnected); }); }}>{t.disconnect}</button></div>
    </dialog>
  </section>;
}
