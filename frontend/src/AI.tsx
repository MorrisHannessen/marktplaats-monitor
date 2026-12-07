import { useEffect, useRef, useState } from 'react';
import type { API, AIStatus } from './types';
import { useT } from './i18n';
import { useFormat } from './i18n/format';

// The AI scam check runs on OpenAI's API with a key an admin pastes here, inside
// a daily budget in dollars (#32). The card shows the model, the spend, the
// status and the key; the key never comes back from the server, only its last
// 4 characters. heading is off on its own page, where the page heading and
// subtitle say the same.
export function AI({ api, telegramReady, heading = true }: { api: API; telegramReady: boolean; heading?: boolean }) {
  const all = useT();
  const t = all.ai;
  const { locale } = useFormat();
  const clock = (ms: number) => new Date(ms).toLocaleTimeString(locale, { hour: '2-digit', minute: '2-digit' });
  // OpenAI bills in dollars, so the budget and the spend are in dollars.
  const dollars = (micro: number) => '$' + (micro / 1e6).toLocaleString(locale, { minimumFractionDigits: 2, maximumFractionDigits: 2 });
  const [status, setStatus] = useState<AIStatus | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const [key, setKey] = useState('');
  const [keyError, setKeyError] = useState('');
  const [confirming, setConfirming] = useState(false);
  // The model being typed while it changes; null otherwise.
  const [model, setModel] = useState<string | null>(null);
  const [modelError, setModelError] = useState('');
  const changeModel = useRef<HTMLButtonElement>(null);
  const [backToChange, setBackToChange] = useState(false);
  useEffect(() => {
    let active = true;
    api<AIStatus>('/api/ai').then(s => { if (active) setStatus(s); }).catch(e => { if (active) setError(e instanceof Error ? e.message : t.loadError); });
    return () => { active = false; };
  }, [api]); // eslint-disable-line react-hooks/exhaustive-deps
  // Focus goes back to Wijzigen once the model field is gone and it can be used again.
  useEffect(() => {
    if (!backToChange || model !== null || busy) return;
    changeModel.current?.focus();
    setBackToChange(false);
  }, [backToChange, model, busy]);
  async function run(action: () => Promise<void>, fail = setError) {
    if (busy) return;
    setBusy(true); setError(''); setNotice(''); setModelError(''); setKeyError('');
    try { await action(); } catch (e) { fail(e instanceof Error ? e.message : all.common.somethingWrong); } finally { setBusy(false); }
  }
  const closeModel = () => { setModel(null); setModelError(''); setBackToChange(true); };
  if (!status) return <section className="ai" aria-label={t.label}>
    {heading && <div className="section-heading"><h3>{t.title}</h3><p>{t.intro}</p></div>}
    {!error && <p className="field-note">{t.loading}</p>}
    {error && <p role="alert" className="field-error">{error}</p>}
  </section>;
  if (!status.available) return <section className="ai" aria-label={t.label}><p className="field-note">{t.unavailable}</p></section>;
  const s = status;
  const paused = s.paused_until_ms > Date.now();
  const saved = s.key === 'saved';
  const state = paused ? (s.pause_reason === 'budget' ? t.pausedBudget(clock(s.paused_until_ms), dollars(s.budget_micro_usd)) : t.pausedUntil(clock(s.paused_until_ms), s.last_error))
    : s.key === 'unreadable' ? t.offUnreadable : !saved ? t.offNoKey : !s.priced ? t.offNoPrice(s.model) : t.running;
  const modelForm = <form noValidate aria-label={t.changeModel} onSubmit={event => {
    event.preventDefault();
    void run(async () => { const next = await api<AIStatus>('/api/ai/model', 'PUT', { model: model ?? '' }); setStatus(next); closeModel(); setNotice(t.modelSaved(next.model)); }, setModelError);
  }}>
    <div className="field"><label htmlFor="ai-model">{t.model}</label>
      <input id="ai-model" value={model ?? ''} placeholder={s.default_model} maxLength={64} autoComplete="off" autoCapitalize="none" spellCheck={false} autoFocus
        aria-describedby={modelError ? 'ai-model-help ai-model-error' : 'ai-model-help'} aria-invalid={modelError ? true : undefined}
        onChange={event => { setModel(event.target.value); setModelError(''); }}
        onKeyDown={event => { if (event.key === 'Escape') { event.preventDefault(); closeModel(); } }} />
      <small id="ai-model-help">{t.modelHelp(s.default_model)}</small>
      {modelError && <p className="field-error" id="ai-model-error" role="alert">{modelError}</p>}
    </div>
    <div className="button-group"><button type="submit" className="primary" disabled={busy}>{t.save}</button>
      <button type="button" className="secondary" disabled={busy} onClick={closeModel}>{t.cancel}</button></div>
  </form>;
  const keyForm = <form noValidate onSubmit={event => {
    event.preventDefault();
    if (!key.trim()) return;
    void run(async () => { setStatus(await api<AIStatus>('/api/ai/key', 'PUT', { api_key: key })); setKey(''); setNotice(t.keySavedNotice); }, setKeyError);
  }}>
    {s.key === 'unreadable' && <p role="alert" className="field-error">{t.keyUnreadable}</p>}
    <div className="field"><label htmlFor="ai-key">{t.key}</label>
      <input id="ai-key" type="password" autoComplete="new-password" spellCheck={false} disabled={busy} value={key}
        placeholder={saved ? t.keySaved(s.key_hint) : t.keyPlaceholder}
        aria-describedby={keyError ? 'ai-key-help ai-key-error' : 'ai-key-help'} aria-invalid={keyError ? true : undefined}
        onChange={event => { setKey(event.target.value); setKeyError(''); }} />
      <small id="ai-key-help">{t.keyHelp}</small>
      {keyError && <p className="field-error" id="ai-key-error" role="alert">{keyError}</p>}
    </div>
    {confirming ? <div className="ai-confirm" role="group" aria-label={t.removeGroup}>
      <p>{t.confirmRemove}</p>
      <div className="button-group"><button type="button" className="primary" autoFocus onClick={() => setConfirming(false)}>{t.keep}</button>
        <button type="button" className="secondary" disabled={busy} onClick={() => { setConfirming(false); void run(async () => { setStatus(await api<AIStatus>('/api/ai/key/delete', 'POST', {})); setNotice(t.removed); }); }}>{t.removeKey}</button></div>
    </div> : <div className="button-group">
      <button type="submit" className="primary" disabled={busy || !key.trim()}>{t.saveKey}</button>
      <button type="button" className="secondary" disabled={busy || !telegramReady} onClick={() => void run(async () => {
        const r = await api<{ status: string }>('/api/ai/test', 'POST', {}); setNotice(r.status); setStatus(await api<AIStatus>('/api/ai'));
      })}>{t.sendTest}</button>
      {s.key !== 'none' && <button type="button" className="link-button" disabled={busy} onClick={() => { setConfirming(true); setNotice(''); }}>{t.removeKey}</button>}
    </div>}
    {!telegramReady && <p className="field-note">{t.needTelegram}</p>}
  </form>;
  return <section className="ai" aria-label={t.label} aria-busy={busy}>
    {heading && <div className="section-heading"><h3>{t.title}</h3><p>{t.intro}</p></div>}
    <dl className="ai-facts">
      <div><dt>{t.model}</dt><dd>{s.model}
        {model === null && <>{' '}<button ref={changeModel} type="button" className="link-button" aria-label={t.changeModel} disabled={busy}
          onClick={() => { setModel(s.model === s.default_model ? '' : s.model); setConfirming(false); setError(''); setNotice(''); setModelError(''); }}>{t.change}</button></>}</dd></div>
      <div><dt>{t.today}</dt><dd>{t.todayValue(s.calls_today, dollars(s.spent_today_micro_usd), dollars(s.budget_micro_usd))}</dd></div>
      <div><dt>{t.month}</dt><dd>{t.monthValue(dollars(s.spent_month_micro_usd), s.calls_month)}</dd></div>
      <div><dt>{t.status}</dt><dd className={paused || !saved || !s.priced ? 'ai-paused' : 'ai-running'}>{state}</dd></div>
    </dl>
    {model !== null ? modelForm : keyForm}
    {error && <p role="alert" className="field-error">{error}</p>}
    {notice && <p role="status">{notice}</p>}
  </section>;
}
