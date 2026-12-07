import { useCallback, useEffect, useRef, useState } from 'react';
import type { API } from './types';
import { useT, type Messages } from './i18n';
import { useFormat } from './i18n/format';
import type { ConnectionBadge } from './Connections';

// The AI buyer's signed-in Marktplaats session (#74): its state and
// disconnecting it. It stands on its own, so it can move to another page; the
// connection row's badge comes from sessionBadge. The server never sends the
// session itself, only its state.
export type SessionStatus = 'ok' | 'needs_login' | 'blocked' | 'challenged' | 'rate_limited';
export interface SessionView { status: SessionStatus; detail: string; connected_at: string | null; status_at: string; used_at: string | null }
// live is MARKTPLAATS_SESSION_LIVE: off, the app uses no session at all.
export interface SessionAnswer { live: boolean; connected: boolean; session: SessionView | null }

const path = '/api/account/marktplaats-session';

// useMarktplaatsSession loads the account's session while enabled, and again
// when the page comes back into view: the sender or another tab may have
// stopped it meanwhile. failed is true while the last load failed; retry
// loads again.
export function useMarktplaatsSession(api: API, enabled: boolean) {
  const [answer, setAnswer] = useState<SessionAnswer | null>(null);
  const [failed, setFailed] = useState(false);
  const [tries, setTries] = useState(0);
  useEffect(() => {
    if (!enabled) return;
    let active = true;
    const load = () => api<SessionAnswer>(path)
      .then(result => { if (active) { setAnswer(result); setFailed(false); } })
      .catch(() => { if (active) setFailed(true); });
    void load();
    const back = () => { if (document.visibilityState !== 'hidden') void load(); };
    window.addEventListener('focus', back);
    document.addEventListener('visibilitychange', back);
    return () => {
      active = false;
      window.removeEventListener('focus', back);
      document.removeEventListener('visibilitychange', back);
    };
  }, [api, enabled, tries]);
  const retry = useCallback(() => setTries(n => n + 1), []);
  return [answer, setAnswer, failed, retry] as const;
}

// sessionBadge is the connection row's badge for a session, or null while
// there is none (the row keeps its own badge then).
export function sessionBadge(answer: SessionAnswer | null, t: Messages['session']): ConnectionBadge | null {
  const s = answer?.session;
  if (!s) return null;
  return { text: t.status[s.status], tone: s.status === 'ok' ? 'running' : 'blocked' };
}

export function MarktplaatsSession({ api, answer, change, failed = false, retry }: { api: API; answer: SessionAnswer | null; change: (next: SessionAnswer) => void; failed?: boolean; retry?: () => void }) {
  const all = useT();
  const t = all.session;
  const { ago } = useFormat();
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState('');
  const [error, setError] = useState('');
  const [asking, setAsking] = useState(false);
  const dialog = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    if (asking) dialog.current?.showModal();
    else if (dialog.current?.open) dialog.current.close();
  }, [asking]);
  async function disconnect() {
    setAsking(false);
    if (busy) return;
    setBusy(true); setError(''); setNotice('');
    try {
      change(await api<SessionAnswer>(path, 'DELETE'));
      setNotice(t.disconnected);
    } catch (e) {
      setError(e instanceof Error ? e.message : all.common.somethingWrong);
    } finally {
      setBusy(false);
    }
  }
  const s = answer?.session ?? null;
  return <section className="marktplaats-session" aria-labelledby="marktplaats-session-title" aria-busy={busy}>
    <div className="section-heading"><h3 id="marktplaats-session-title">{t.title}</h3><p>{t.intro}</p></div>
    {failed && <div role="alert"><p className="field-error">{t.loadError}</p>{retry && <div className="button-group"><button type="button" className="secondary" onClick={retry}>{t.retry}</button></div>}</div>}
    {answer && !answer.live && <p className="field-note" role="status">{t.off}</p>}
    {answer === null ? !failed && <p className="field-note">{t.loading}</p>
      : !s ? <p className="field-note">{t.none} {t.connectLater}</p>
        : <>
          <p><span className={'badge ' + (s.status === 'ok' ? 'running' : 'blocked')}>{t.status[s.status]}</span>{' '}
            <span className="field-note">{[s.connected_at && t.connected(ago(Date.parse(s.connected_at))), s.used_at && t.used(ago(Date.parse(s.used_at)))].filter(Boolean).join(' · ')}</span></p>
          <p className="field-note">{t.explain[s.status]}</p>
          <div className="button-group"><button type="button" className="secondary" disabled={busy} onClick={() => setAsking(true)}>{t.disconnect}</button></div>
        </>}
    {error && <p role="alert" className="field-error">{error}</p>}
    {notice && <p role="status">{notice}</p>}
    <dialog ref={dialog} aria-labelledby="session-disconnect-title" aria-describedby="session-disconnect-text" onCancel={() => setAsking(false)}>
      <h2 id="session-disconnect-title">{t.dialogTitle}</h2><p id="session-disconnect-text">{t.dialogText}</p>
      <div className="button-group"><button type="button" className="primary" autoFocus onClick={() => setAsking(false)}>{t.keep}</button><button type="button" className="secondary" disabled={busy} onClick={() => void disconnect()}>{t.disconnect}</button></div>
    </dialog>
  </section>;
}
