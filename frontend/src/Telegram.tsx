import { useEffect, useRef, useState } from 'react';
import type { API, Task, TelegramInfo } from './types';
import { useT } from './i18n';
import { TelegramCard, paperPlane } from './TelegramCard';

export interface TelegramDraft { token: string; dirty: boolean }

// ?text= types /newbot into the message bar, so it's one tap on Send (Telegram ignores it on old apps).
const botFather = 'https://t.me/BotFather?text=/newbot';
// Wait this long after the last keystroke before asking Telegram about a token.
const checkAfter = 400;
const canPaste = () => typeof navigator.clipboard?.readText === 'function';

// The shared bot, for admins. Without a working token: make a bot in BotFather
// and paste its token, which Telegram is asked about before it can be saved.
// With one: your own chat (the same sheet as everywhere), the bot and how many
// chats are linked, and the token field only behind Token vervangen.
export function Telegram({ info, draft, change, api, task, working, online, ready, refresh }: {
  info: TelegramInfo | null; draft: TelegramDraft; change: (draft: TelegramDraft) => void;
  api: API; task: Task; working: boolean; online: boolean; ready: boolean; refresh: () => Promise<void>;
}) {
  const all = useT(), t = all.telegram.bot;
  const [message, setMessage] = useState('');
  const [replacing, setReplacing] = useState(false);
  // What Telegram said about the token in the field: nothing yet, its bot, or why not.
  const [check, setCheck] = useState<{ token: string; bot?: string; error?: string } | null>(null);
  const disabled = working || !online;
  const token = draft.token.trim();
  const unreadable = info?.token_state === 'unreadable';
  const works = !!info?.token_configured && !unreadable;
  // No bot at all yet. An unreadable token wants the same token again, not a new bot.
  const fresh = !works && !unreadable;
  const said = useRef<HTMLParagraphElement>(null);
  // A draft that survived a page change keeps the field open.
  const open = !works || replacing || draft.dirty;

  useEffect(() => {
    if (!token || !online) { setCheck(null); return; }
    let active = true;
    setCheck({ token });
    const timer = setTimeout(() => {
      api<{ bot: string }>('/api/telegram/check', 'POST', { token }).then(
        found => { if (active) setCheck({ token, bot: found.bot }); },
        failure => { if (active) setCheck({ token, error: failure instanceof Error ? failure.message : all.common.somethingWrong }); });
    }, checkAfter);
    return () => { active = false; clearTimeout(timer); };
  }, [api, token, online]); // eslint-disable-line react-hooks/exhaustive-deps
  // A save closes the field, and the button that had focus with it: the focus goes to what it said.
  useEffect(() => { if (message && !open) said.current?.focus({ preventScroll: true }); }, [message, open]);
  const looked = check?.token === token ? check : null;
  const found = looked?.bot;

  const type = (value: string) => { change({ token: value, dirty: value !== '' }); setMessage(''); };
  async function paste() {
    try { const text = (await navigator.clipboard.readText()).trim(); if (text) type(text); }
    catch { /* refused: a normal paste in the field still works */ }
  }
  function save() {
    if (disabled || !info || !found) return;
    void task(async () => {
      const result = await api<TelegramInfo>('/api/telegram', 'PUT', { token });
      change({ token: '', dirty: false });
      setReplacing(false);
      setMessage(info.bot && info.bot !== result.bot ? t.otherBot(result.bot) : t.saved(result.bot));
      await refresh();
    });
  }
  function cancel() { setReplacing(false); change({ token: '', dirty: false }); }

  return <section id="telegram-section" aria-label={t.label}>
    {works && info && <dl className="telegram-rows">
      <div><dt>{t.yourChat}</dt><dd><TelegramCard row api={api} admin ready={ready} online={online} working={working} unsaved={false} refresh={refresh} /></dd></div>
      <div><dt>{t.name}</dt><dd>{info.bot ? `@${info.bot}` : t.unknown}</dd></div>
      <div><dt>{t.chats}</dt><dd>{t.people(info.linked_chats, info.blocked_chats)}</dd></div>
    </dl>}
    <p id="telegram-message" ref={said} tabIndex={-1} role="status" className="muted" hidden={!message}>{message}</p>
    {works && !open && <button type="button" className="link-button telegram-replace" onClick={() => { setReplacing(true); setMessage(''); }}>{t.replace}</button>}
    {open && <form id="telegram-form" className="telegram-setup" onSubmit={event => { event.preventDefault(); save(); }}>
      {unreadable && <p role="alert" className="field-error">{t.tokenUnreadable}</p>}
      {fresh && <>
        <p>{t.setup}</p>
        <a className="button-link telegram-botfather" href={botFather} target="_blank" rel="noopener noreferrer">{paperPlane}{t.botFather}</a>
      </>}
      <div className="field">
        <label htmlFor="bot-token">{t.token}</label>
        <div className="telegram-token">
          <input id="bot-token" type="password" autoComplete="new-password" spellCheck={false} disabled={disabled} value={draft.token} placeholder={t.tokenPlaceholder}
            aria-describedby="token-check" aria-invalid={!!looked?.error || undefined} onChange={event => type(event.target.value)} />
          {!draft.token && canPaste() && <button type="button" className="secondary" disabled={disabled} onClick={() => void paste()}>{t.paste}</button>}
        </div>
        <div id="token-check" aria-live="polite">{token && online && (found ? <p className="telegram-found"><b>{`@${found}`}</b><span>{t.found}</span></p>
          : looked?.error ? <p className="field-error">{looked.error}</p> : <p className="muted">{t.checking}</p>)}</div>
      </div>
      {!fresh && <p className="field-note">{t.replaceNote}</p>}
      <div className="button-group">
        {works && <button type="button" className="secondary" disabled={working} onClick={cancel}>{t.cancel}</button>}
        <button type="submit" id="save-telegram" className="primary" disabled={disabled || !info || !found}>{t.save}</button>
      </div>
    </form>}
  </section>;
}
