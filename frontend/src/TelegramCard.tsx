import { useEffect, useLayoutEffect, useRef, useState, type FormEvent, type ReactNode } from 'react';
import { Doodle } from './doodles';
import { useT } from './i18n';
import { useFormat } from './i18n/format';
import { hasMouse } from './device';
import { APIError } from './api';
import { needsReauth, ReauthBlock, useReauth } from './Reauth';
import type { API, Config, TelegramCode, TelegramLink } from './types';

const linkPath = '/api/account/telegram';
const pollEvery = 2000;
const laterKey = 'telegram-later-ms';
const laterFor = 30 * 24 * 60 * 60 * 1000;
// A tap on Open Telegram that leaves the page in view this long found no app.
const openWait = 2000;
// Back from Telegram without a link: the bot gets this long to handle Start
// before the sheet asks again.
const backWait = 3000;

function putOff() {
  try { return Date.now() - Number(window.localStorage.getItem(laterKey)) < laterFor; }
  catch { return false; }
}
function rememberLater() {
  try { window.localStorage.setItem(laterKey, String(Date.now())); }
  catch { /* the dashboard asks again next visit */ }
}

type Phone = 'ios' | 'android' | 'other';
// iPadOS says it is a Mac, but a Mac has no touch points.
export function phoneKind(): Phone {
  const agent = navigator.userAgent;
  if (/Android/i.test(agent)) return 'android';
  if (/iPhone|iPad|iPod/.test(agent) || navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1) return 'ios';
  return 'other';
}
const stores: Record<Phone, string> = {
  ios: 'https://apps.apple.com/app/telegram-messenger/id686449807',
  android: 'https://play.google.com/store/apps/details?id=org.telegram.messenger',
  other: 'https://telegram.org/apps',
};

// The ways into the bot's chat with the code. The server's t.me link is a
// universal link on an iPhone: with the app there, iOS opens it without a page
// in between. Android goes straight to the app, or to the Play Store without
// one. Telegram Desktop answers tg:// links.
export function telegramLinks(url: string) {
  const parsed = new URL(url);
  const query = `domain=${encodeURIComponent(parsed.pathname.replace(/^\//, ''))}&start=${encodeURIComponent(parsed.searchParams.get('start') ?? '')}`;
  return {
    web: url,
    desktop: `tg://resolve?${query}`,
    android: `intent://resolve?${query}#Intent;scheme=tg;S.browser_fallback_url=${encodeURIComponent(stores.android)};end`,
  };
}

// The code is drawn here because the CSP allows images only from this site. The
// white edge is part of a QR code: a scanner needs it, in every theme.
function QRCode({ rows, label }: { rows: boolean[][]; label: string }) {
  const edge = 4, size = rows.length + edge * 2;
  const squares = rows.flatMap((row, y) => row.map((black, x) => black ? `M${x} ${y}h1v1h-1z` : '')).join('');
  return <svg className="telegram-qr" viewBox={`${-edge} ${-edge} ${size} ${size}`} role="img" aria-label={label} shapeRendering="crispEdges">
    <rect x={-edge} y={-edge} width={size} height={size} fill="#fff" /><path d={squares} fill="#000" />
  </svg>;
}

export const paperPlane = <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M2.5 11.2 20.6 4.1c.8-.3 1.6.4 1.4 1.3l-3.1 14.6c-.2.9-1.2 1.3-2 .8l-4.6-3.4-2.3 2.2c-.3.3-.8.1-.8-.3l.2-3.6 8.2-7.4c.2-.2 0-.5-.3-.3L7.2 14.3l-4.3-1.4c-.9-.3-.9-1.4-.4-1.7z" /></svg>;

// The sheet that links Telegram: from the bottom on a phone, a dialog on a wider
// screen. It takes the focus to its main button, or to its heading.
function PromptSheet({ close, wide, children }: { close: () => void; wide: boolean; children: ReactNode }) {
  const dialog = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const sheet = dialog.current;
    if (!sheet || sheet.open) return;
    sheet.showModal();
    (sheet.querySelector<HTMLElement>('.primary') ?? sheet.querySelector<HTMLElement>('h2'))?.focus();
  }, []);
  // Closed before it leaves the page, so the focus goes back to where it was.
  useLayoutEffect(() => { const sheet = dialog.current; return () => { if (sheet?.open) sheet.close(); }; }, []);
  return <dialog ref={dialog} className={'add-sheet telegram-prompt' + (wide ? ' is-wide' : '')} aria-labelledby="telegram-prompt-title"
    onCancel={event => { event.preventDefault(); close(); }} onClick={event => { if (event.target === event.currentTarget) close(); }}>
    <div className="add-sheet-body"><Doodle name="plane" className="telegram-prompt-plane" />{children}</div>
  </dialog>;
}

// An account's own Telegram chat: link it, see it, test it and unlink it. Nudge is
// the dashboard's version, which only shows when there is something to do. Prompt
// is the popup right after a product is added: it asks once, and closes itself
// when there is nothing to ask (no bot, or a chat that is linked already). Every
// Koppel Telegram opens the same sheet, which makes its code as it opens, so one
// tap or one scan reaches the bot. Linking and unlinking change the account's
// products, so with unsaved edits they wait. Row is one line on the Telegram connection's
// page: your chat's name, or the button that opens the sheet. It has no product,
// so its sheet speaks of alerts in general.
export function TelegramCard({ api, admin, ready, online, working, unsaved, product, nudge, prompt, row, refresh }: {
  api: API; admin: boolean; ready: boolean; online: boolean; working: boolean; unsaved: boolean;
  product?: Config; nudge?: boolean; prompt?: () => void; row?: boolean; refresh: () => Promise<void>;
}) {
  const all = useT(), t = all.telegram.own, { euro } = useFormat();
  const [link, setLink] = useState<TelegramLink | null>(null);
  // until: when the code runs out by this browser's own clock.
  const [code, setCode] = useState<(TelegramCode & { until: number }) | null>(null);
  // A phone opens the Telegram app; a computer shows the QR code and Telegram Desktop (#35).
  const [phone] = useState(() => !hasMouse());
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const [started, setStarted] = useState(false);
  const [later, setLater] = useState(putOff);
  // The sheet opened by the card's own button; the prompt is the sheet itself.
  const [asked, setAsked] = useState(false);
  // On a phone: asking, Telegram didn't open, or back without a link yet.
  const [step, setStep] = useState<'ask' | 'missing' | 'back'>('ask');
  const card = useRef<HTMLDivElement>(null);
  const query = product?.search.query;
  const sheetBody = useRef<HTMLDivElement>(null);
  const title = useRef<HTMLParagraphElement>(null);
  const sheetTitle = useRef<HTMLHeadingElement>(null);
  // armed: Open Telegram was tapped; left: the page went away after that.
  const armed = useRef(false), left = useRef(false);
  const openTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const fetching = useRef(false);
  // Counts the sheet's openings, so a code that comes in after it closed is dropped.
  const round = useRef(0);
  const sheetOpen = !!prompt || asked;
  // A linked chat outlives this session: a code needs proof it's the owner
  // first (#158). Loaded only while the sheet is open, and again at each opening.
  const reauth = useReauth(api, sheetOpen);
  const [proving, setProving] = useState(false);
  const [proofError, setProofError] = useState('');
  // The proof view: before a code is made, and again when the proof ran out.
  const proof = sheetOpen && !!link && link.state !== 'linked' && reauth.needed && !code;
  const message = (failure: unknown) => failure instanceof Error ? failure.message : all.common.somethingWrong;
  const show = (next: TelegramLink) => { setLink(next); if (next.state === 'linked') setCode(null); };

  // Look again when the page sees the link change: another tab, /stop or a block.
  useEffect(() => {
    if (!online) return;
    let active = true;
    api<TelegramLink>(linkPath).then(next => { if (active) { show(next); setError(''); } }).catch(failure => { if (active) setError(message(failure)); });
    return () => { active = false; };
  }, [api, online, ready]);

  // The sheet makes its code as it opens, so Open Telegram is a real link at
  // once. A code that runs out is replaced while the sheet is open.
  // Only once this session's proof is known to be there, or couldn't be
  // looked up (the server's 403 then brings the block).
  const wantsCode = sheetOpen && online && !!link?.bot && link.state !== 'linked' && !code && !error && (reauth.state ? !reauth.needed : reauth.failed);
  useEffect(() => {
    if (!wantsCode || fetching.current) return;
    fetching.current = true;
    setStarted(true);
    const mine = round.current;
    api<TelegramCode>(linkPath + '/link', 'POST', {})
      .then(next => {
        // Timed from its arrival: a phone whose clock is off would otherwise
        // see every code as run out, and ask for one after another.
        if (round.current === mine) setCode({ ...next, until: Date.now() + (next.ttl_ms ?? next.expires_ms - Date.now()) });
      }, failure => {
        if (round.current !== mine) return;
        // The proof ran out meanwhile: the sheet asks for it, then for a code.
        // Without the proof state (it couldn't be loaded) the block can't
        // show: the error does, with Retry, which tries the state again too.
        if (needsReauth(failure)) { reauth.stale(); if (!reauth.state) setError(message(failure)); }
        else setError(message(failure));
      })
      .finally(() => { fetching.current = false; });
  }, [wantsCode]);

  useEffect(() => {
    if (!code) return;
    const look = () => {
      if (Date.now() >= code.until) { setCode(null); return; }
      // A failed look is simply tried again on the next tick.
      api<TelegramLink>(linkPath).then(next => { show(next); if (next.state === 'linked') void refresh(); }).catch(() => {});
    };
    const timer = setInterval(look, pollEvery);
    // A phone pauses the timers of a tab it leaves for Telegram, so coming back looks at once.
    const back = () => { if (!document.hidden) look(); };
    document.addEventListener('visibilitychange', back);
    return () => { clearInterval(timer); document.removeEventListener('visibilitychange', back); };
  }, [api, code, refresh]);

  // After a tap on Open Telegram: a phone that never left the page found no
  // Telegram app, and one that comes back without a link gets the way in again.
  // A chooser between Telegram apps takes the focus, which counts as leaving.
  useEffect(() => {
    if (!sheetOpen || !phone) return;
    let back: ReturnType<typeof setTimeout> | undefined;
    const change = () => {
      clearTimeout(back);
      if (!armed.current) return;
      if (document.hidden) { left.current = true; return; }
      if (left.current) back = setTimeout(() => setStep('back'), backWait);
    };
    const blur = () => { if (armed.current) left.current = true; };
    document.addEventListener('visibilitychange', change);
    window.addEventListener('blur', blur);
    return () => { clearTimeout(back); document.removeEventListener('visibilitychange', change); window.removeEventListener('blur', blur); };
  }, [sheetOpen, phone]);
  useEffect(() => () => clearTimeout(openTimer.current), []);
  function opening() {
    armed.current = true;
    left.current = false;
    clearTimeout(openTimer.current);
    openTimer.current = setTimeout(() => { if (!left.current && !document.hidden) setStep('missing'); }, openWait);
  }

  // A change of state removes the button that had focus, so focus moves to the
  // first line of the card or the sheet. Focus somewhere else stays where it is,
  // and opening or closing the sheet leaves it to the dialog.
  const linkState = link?.state ?? 'loading';
  const view = sheetOpen ? `sheet ${linkState === 'linked' ? 'linked' : proof ? 'proof' : step}` : `card ${linkState}`;
  const shown = useRef(view);
  useEffect(() => {
    const from = shown.current;
    shown.current = view;
    if (from === view || from.endsWith('loading')) return;
    const active = document.activeElement, lost = !active || active === document.body;
    const opened = from.startsWith('card') && view.startsWith('sheet'), closed = from.startsWith('sheet') && view.startsWith('card');
    // A closed sheet gives the focus back to its button, unless the card changed and that is gone.
    if (opened || closed && !lost) return;
    const box = sheetOpen ? sheetBody.current : card.current;
    if (!lost && !box?.contains(active)) return;
    // The proof view starts at its field.
    const field = view === 'sheet proof' ? document.getElementById('telegram-reauth') : null;
    (field ?? (sheetOpen ? sheetTitle.current : title.current))?.focus({ preventScroll: true });
  }, [view]);

  // Nothing to ask: the popup goes before it ever shows. So it does when the
  // link can't be loaded; the dashboard's nudge says so instead.
  const nothingToAsk = !link ? !!error : !link.bot && link.state === 'none' || link.state === 'linked' && !started;
  useEffect(() => { if (prompt && nothingToAsk) prompt(); }, [prompt, nothingToAsk]);

  async function run(action: () => Promise<void>) {
    setBusy(true); setError(''); setNotice('');
    try { await action(); }
    catch (failure) { setError(message(failure)); }
    finally { setBusy(false); }
  }
  function openSheet() { setStep('ask'); setError(''); setNotice(''); setProofError(''); setAsked(true); }
  // Not now or Klaar. After the popup the dashboard's nudge waits, as after Later.
  function closeSheet() {
    clearTimeout(openTimer.current);
    round.current++; armed.current = false;
    setCode(null); setStep('ask'); setError(''); setProofError(''); reauth.setSecret('');
    if (!prompt) { setAsked(false); return; }
    if (link?.state !== 'linked') { rememberLater(); setLater(true); }
    prompt();
  }
  const unlink = () => void run(async () => {
    await api(linkPath + '/unlink', 'POST', {});
    show(await api<TelegramLink>(linkPath));
    await refresh();
  });
  const test = () => void run(async () => {
    try {
      await api(linkPath + '/test', 'POST', {});
      setNotice(t.testSent);
    } catch (failure) {
      // A refusal can mean the bot is blocked. The card then says so itself.
      const next = await api<TelegramLink>(linkPath).catch(() => link);
      if (next) show(next);
      await refresh();
      if (next?.state === 'linked') throw failure;
    }
  });

  const max = product?.notifications.max_price_eur ?? null;
  const price = max === null ? undefined : euro(max * 100);

  // The sheet's views: the way in (a link on a phone, the QR code on a computer),
  // no Telegram app, back without a link, and linked.
  function sheetView(link: TelegramLink) {
    const heading = (text: string) => <h2 id="telegram-prompt-title" ref={sheetTitle} tabIndex={-1}>{text}</h2>;
    const close = (label: string, primary = false) => <button type="button" className={primary ? 'primary' : 'secondary'} onClick={closeSheet}>{label}</button>;
    const failed = error && <p role="alert" className="field-error">{error}</p>;
    const body = (children: ReactNode) => <div ref={sheetBody} className="telegram-card is-prompt">{children}</div>;
    if (link.state === 'linked') return body(<>
      {heading(t.linked(link.first_name))}
      <p>{t.linkedText(link.bot, query, price)}</p>
      <div className="telegram-foot">{close(t.done, true)}</div>
    </>);

    const locked = !online || working;
    const sample = max !== null && query && <div className="telegram-sample-box">
      <p className="telegram-sample-label">{t.sampleLabel}</p>
      <div className="telegram-sample"><span className="telegram-sample-icon">{paperPlane}</span>
        <span className="telegram-sample-top"><b>{t.sampleFrom}</b><span>{t.sampleNow}</span></span>
        <b className="telegram-sample-line">{query} · {euro((Math.floor(max * .93) || max) * 100)}</b>
        <span className="telegram-sample-line">{t.sampleLine}</span>
      </div>
    </div>;
    const intro = link.state === 'blocked' && <p className="telegram-warning">{t.blocked(link.bot)}</p>;
    const title = heading(link.state === 'blocked' ? t.relink : t.promptTitle);
    if (proof && reauth.state) return body(proofView(reauth.state.password, reauth.state.mail === false, title, intro));

    if (!phone) return body(<>
      {title}
      {intro}
      <div className="telegram-scan">
        <div className="telegram-scan-text"><p>{t.scanText(query, price)}</p>{sample}</div>
        {code ? <figure className="telegram-scan-code"><QRCode rows={code.qr} label={t.qr} /><figcaption>{t.validFor}</figcaption></figure>
          : <div className="telegram-scan-code is-empty" aria-hidden="true" />}
      </div>
      {failed}
      {code && <p className="telegram-wait" role="status">{t.waiting}</p>}
      <div className="telegram-foot">{close(t.notNow)}
        {code ? <a className="button-link" href={telegramLinks(code.url).desktop}>{t.desktop}</a>
          // Without a code (refused, or too many this hour) the button asks for one again.
          : error && <button type="button" className="primary" disabled={locked} onClick={() => setError('')}>{t.retry}</button>}</div>
      {code && <p className="muted telegram-web">{t.web} <a href={code.url} target="_blank" rel="noopener noreferrer">{code.url.split('?')[0].replace(/^https:\/\//, '')}</a></p>}
    </>);

    const kind = phoneKind();
    const href = code && !locked ? (kind === 'android' ? telegramLinks(code.url).android : code.url) : undefined;
    // An <a> all along, so the focus stays on it when the code comes in. A
    // refused code makes it a real button that asks for one again.
    const openLink = (label: string) => error && !code
      ? <button type="button" className="primary" disabled={locked} onClick={() => setError('')}>{t.retry}</button>
      : <a className="button-link telegram-open primary" href={href} role={href ? undefined : 'button'} tabIndex={0}
        aria-disabled={href ? undefined : true} target={kind === 'android' ? undefined : '_blank'} rel="noopener noreferrer"
        onClick={event => { if (!href) { event.preventDefault(); return; } opening(); }}>{label}</a>;
    const store = (label: string, primary = false) => <a className={'button-link' + (primary ? ' telegram-open primary' : '')} href={stores[kind]} target="_blank" rel="noopener noreferrer">{label}</a>;
    if (step === 'missing') return body(<>
      {heading(t.missingTitle)}
      <p>{t.missingText}</p>
      <div className="telegram-foot">{close(t.notNow)}{store(t.install, true)}</div>
      <button type="button" className="link-button telegram-again" onClick={() => setStep('ask')}>{t.tryAgain}</button>
    </>);
    if (step === 'back') return body(<>
      {heading(t.backTitle)}
      <p>{t.backText(link.bot)}</p>
      {failed}
      <div className="telegram-foot">{close(t.notNow)}{openLink(t.openApp)}</div>
      <p className="muted">{t.noApp} {store(t.install)}</p>
    </>);
    return body(<>
      {title}
      {intro}
      <p>{t.promptText(query, price)}</p>
      {sample}
      {failed}
      <div className="telegram-foot">{close(t.notNow)}{openLink(t.openApp)}</div>
      <p className="muted">{t.needs}</p>
    </>);
  }

  // "Eerst even: ben jij het?" in the sheet. Ga verder sends the password or
  // code; the code for Telegram follows by itself. Without a password and
  // with email off, nothing can prove it here: only Niet nu.
  function proofView(password: boolean, mailOff: boolean, title: ReactNode, intro: ReactNode) {
    const r = all.reauth;
    const stuck = !password && mailOff;
    async function go(event: FormEvent) {
      event.preventDefault();
      if (proving) return;
      setProving(true); setProofError('');
      try { await reauth.prove(password ? r.missingPassword : r.missingCode); setStep('ask'); setError(''); }
      catch (failure) {
        setProofError(failure instanceof Error && failure.message ? failure.message : all.common.somethingWrong);
        if (failure instanceof APIError && failure.body.field === 'reauth') document.getElementById('telegram-reauth')?.focus();
      }
      finally { setProving(false); }
    }
    const closeButton = <button type="button" className={stuck ? 'primary' : 'secondary'} onClick={closeSheet}>{t.notNow}</button>;
    return <form onSubmit={event => void go(event)} noValidate>
      {title}
      {intro}
      <ReauthBlock api={api} reauth={reauth} level={3} inputId="telegram-reauth" invalid={!!proofError} errorId="telegram-reauth-error" disabled={proving || !online}
        text={password ? r.telegramPassword : r.telegramCode(reauth.state?.email ?? '')} />
      {proofError && <p id="telegram-reauth-error" role="alert" className="field-error">{proofError}</p>}
      <div className="telegram-foot">{closeButton}
        {!stuck && <button type="submit" className="primary" disabled={proving || !online}>{proving ? r.going : r.go}</button>}</div>
    </form>;
  }

  const sheet = sheetOpen && link ? <PromptSheet close={closeSheet} wide={!phone && link.state !== 'linked'}>{sheetView(link)}</PromptSheet> : null;
  if (prompt) return nothingToAsk ? null : sheet;
  return <>{cardView()}{sheet}</>;

  function cardView() {
    const failure = !sheetOpen && error && <p role="alert" className="field-error">{error}</p>;
    if (!link) return nudge ? null : failure || <p className="field-note">{t.loading}</p>;
    if (!link.bot && link.state === 'none') return nudge || row ? null : <p className="field-note">{admin ? t.noBotAdmin : t.noBot}</p>;
    if (nudge && !started && (link.state === 'linked' || link.state === 'none' && later)) return null;
    if (row) return <div ref={card} className="telegram-row">
      {link.state === 'linked' ? <p ref={title} tabIndex={-1}>{t.linkedShort(link.first_name)}</p>
        : link.state === 'blocked' ? <><p ref={title} tabIndex={-1} className="telegram-warning">{t.blockedShort}</p><button type="button" className="primary" disabled={working || !online} onClick={openSheet}>{t.relink}</button></>
        : <button type="button" className="primary" disabled={working || !online} onClick={openSheet}>{t.connectShort}</button>}
      {failure}
    </div>;

    const locked = busy || working || !online;
    const changes = locked || unsaved;
    const first = (text: string, heading = false) => <p className={heading ? 'telegram-title' : undefined} ref={title} tabIndex={-1}>{text}</p>;
    const saveFirst = unsaved && <small>{t.saveFirst}</small>;
    const connectButton = (label: string) => <button type="button" className="primary" disabled={changes} onClick={openSheet}>{label}</button>;
    const unlinkButton = <button type="button" className="secondary" disabled={changes} onClick={unlink}>{t.unlink}</button>;

    if (link.state === 'linked') return <div ref={card} className="telegram-card">
      {first(t.linked(link.first_name), true)}
      <p>{t.chatWith(link.bot)}</p>
      {failure}
      <div className="telegram-foot">{notice && <span role="status">{notice}</span>}{saveFirst}<div className="button-group"><button type="button" className="secondary" disabled={locked} onClick={test}>{t.test}</button>{unlinkButton}</div></div>
    </div>;
    if (link.state === 'blocked') return <div ref={card} className="telegram-card telegram-blocked">
      {first(t.blocked(link.bot))}
      {failure}
      <div className="telegram-foot">{saveFirst}<div className="button-group">{unlinkButton}{connectButton(t.relink)}</div></div>
    </div>;
    if (nudge) return <div ref={card} className="telegram-card telegram-nudge">
      {first(t.nudge(query ?? '', price))}
      {failure}
      <div className="button-group"><button type="button" className="secondary" onClick={() => { rememberLater(); setLater(true); }}>{t.later}</button>{connectButton(t.connect)}</div>
    </div>;
    return <div ref={card} className="telegram-card">
      {first(t.pitch(query ?? '', price))}
      <p className="muted">{t.needs}</p>
      {failure}
      <div className="telegram-foot">{saveFirst}{connectButton(t.connect)}</div>
    </div>;
  }
}
