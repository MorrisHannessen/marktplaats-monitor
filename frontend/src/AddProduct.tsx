import { useEffect, useRef, useState, type ReactNode } from 'react';
import { runPriceCheck } from './api';
import { Doodle, type DoodleName } from './doodles';
import { FieldError, fromDraft, toDraft } from './fields';
import { useT } from './i18n';
import { useFormat } from './i18n/format';
import { replaceable } from './Dashboard';
import { Ruler, type RulerZone } from './Ruler';
import type { API, Config, DashboardView } from './types';

// kind is stable; label and explanation come from the server in the page's language.
interface Range { kind: 'lowball' | 'good_deal' | 'fair'; label: string; low_cents: number; high_cents: number; explanation: string }
// price_type: FIXED, or MIN_BID for "Bieden vanaf" (missing in checks stored before bids counted).
interface PriceGroup { label: string; items: { id: string; title: string; url: string; price_cents: number; price_type?: string }[]; median_cents: number | null; common: Range | null; ranges: Range[]; note: string }
export interface PriceCheck { query: string; fetched: number; groups: PriceGroup[] }
export type Check = { state: 'idle' | 'loading' | 'error'; message?: string } | { state: 'done'; result: PriceCheck };
// What a price check says for the ruler: the group with a usual price (or the
// first), its prices, the good-deal zone and its top as the suggested max.
export function marketOf(check: Check) {
  const group = check.state === 'done' ? check.result.groups.find(g => g.common) ?? check.result.groups[0] : undefined;
  const good = group?.ranges.find(r => r.kind === 'good_deal');
  const zones: RulerZone[] = good ? [{ from: good.low_cents, to: good.high_cents, label: good.label, kind: 'good' }] : [];
  const prices = group?.common ? group.items.map(item => item.price_cents) : [];
  return { group, good, zones, prices, suggestion: good ? Math.round(good.high_cents / 100) : null };
}
const distances = ['5', '10', '25', '50'];

// "PS5 Slim onder €300" → query and max price, like /api/track does on the server.
const pricePattern = /\s*(?:(?:voor|onder|beneden|tot|max(?:imaal|imum)?|for|under|below|up to|<)\s*)?(?:€\s*(\d{1,6}(?:[.,]\d{1,2})?)|(\d{1,6}(?:[.,]\d{1,2})?)\s*(?:€|euros?\b|eur\b))/i;
export function parsePrompt(prompt: string) {
  let max = '';
  const match = pricePattern.exec(prompt);
  if (match) { max = String(Math.round(Number((match[1] || match[2]).replace(',', '.')))); prompt = prompt.replace(match[0], ' '); }
  const query = prompt.replace(/^\s*(?:ik\s+zoek|zoek(?:\s+naar)?|ik\s+wil|vind)\s+/i, '').replace(/^\s*(?:een|de|het)\s+/i, '')
    .replace(/\b(?:goedkoop|goedkope)\b/gi, ' ').replace(/\s+/g, ' ').trim().replace(/^[.,!?-]+|[.,!?-]+$/g, '').trim();
  return { query, max: max === '0' ? '' : max };
}

// One setting as a card: a drawing, what it is, and what it is set to now.
function SettingCard({ doodle, label, value, onClick, children }: { doodle: DoodleName; label: string; value: string; onClick?: () => void; children?: ReactNode }) {
  const inner = <><Doodle name={doodle} /><span className="setting-text"><small>{label}</small>{' '}<b>{value}</b></span>{children ?? (onClick && <span className="setting-chevron" aria-hidden="true">›</span>)}</>;
  return onClick ? <button type="button" className="setting-card" onClick={onClick}>{inner}</button> : <div className="setting-card">{inner}</div>;
}

export function AddProduct({ api, data, prompt: initialPrompt, working, online, setDirty, create }: {
  api: API; data: DashboardView; prompt: string; working: boolean; online: boolean;
  setDirty: (dirty: boolean) => void;
  // replace: the product this one stops, for a normal account at its limit (#15).
  create: (config: Config, replace?: { id: string; revision: number }) => void;
}) {
  const t = useT().addProduct, { euro } = useFormat();
  // A normal account at its limit swaps: the page says so before anything is typed.
  const current = replaceable(data);
  const currentMax = current?.config.notifications.max_price_eur ?? null;
  const telegramReady = data.telegram.ready;
  // Alerts by email only, without a Telegram chat (#33).
  const byEmail = !!data.telegram.email && data.telegram.chat === false;
  const [prompt, setPrompt] = useState(initialPrompt);
  const [query, setQuery] = useState('');
  const [max, setMax] = useState('');
  const [check, setCheck] = useState<Check>({ state: 'idle' });
  const [telegram, setTelegram] = useState(telegramReady);
  const [postcode, setPostcode] = useState('');
  const [distance, setDistance] = useState('');
  const [error, setError] = useState<FieldError | null>(null);
  const sequence = useRef(0);
  const started = useRef(false);
  const section = useRef<HTMLElement>(null);
  const whereDialog = useRef<HTMLDialogElement>(null);
  const opener = useRef<HTMLElement | null>(null);

  function look(text: string) {
    const parsed = parsePrompt(text);
    if (!parsed.query) { setError(new FieldError('query', t.errors.query)); document.getElementById('add-prompt')?.focus(); return; }
    setError(null); setQuery(parsed.query); setDirty(true);
    if (parsed.max) setMax(parsed.max);
    const run = ++sequence.current;
    setCheck({ state: 'loading' });
    // One explicit search by a scraper; the product can be followed before it returns.
    runPriceCheck<PriceCheck>(api, parsed.query)
      .then(result => { if (run === sequence.current) setCheck({ state: 'done', result }); })
      .catch(failure => { if (run === sequence.current) setCheck({ state: 'error', message: failure instanceof Error ? failure.message : '' }); });
  }
  useEffect(() => {
    if (initialPrompt && !started.current) { started.current = true; look(initialPrompt); }
    return () => { sequence.current++; };
  }, []);
  // A field with an error gets the focus; one in a sheet opens the sheet first.
  useEffect(() => {
    if (!error) return;
    if (error.field === 'postcode' || error.field === 'distance') openSheet();
    section.current?.querySelector<HTMLElement>(`#${error.field === 'query' ? 'add-prompt' : `add-${error.field}`}`)?.focus();
  }, [error]);

  function openSheet() {
    if (document.activeElement instanceof HTMLElement && !document.activeElement.closest('dialog')) opener.current = document.activeElement;
    const dialog = whereDialog.current;
    if (dialog && !dialog.open) dialog.showModal();
  }
  function closeSheet() {
    if (whereDialog.current?.open) whereDialog.current.close();
    opener.current?.focus();
  }
  const touch = () => { setError(null); setDirty(true); };
  const focusMax = () => document.getElementById('add-notify-max')?.focus();

  function submit() {
    if (working || !online) return;
    const draft = toDraft(data.defaults);
    // A Dutch keyboard types a comma: "249,50" and "2,5" are decimals too.
    Object.assign(draft, { query, 'notify-max': max.trim().replace(',', '.'), postcode: postcode.trim(), distance: distance.trim().replace(',', '.'), 'notifications-enabled': notifying });
    try {
      const config = fromDraft(data.defaults, draft, telegramReady);
      config.monitor.enabled = false;
      create(config, current ? { id: current.id, revision: current.revision } : undefined);
    } catch (failure) {
      if (!(failure instanceof FieldError)) throw failure;
      setError(new FieldError(failure.field, t.errors[failure.field] ?? failure.message));
    }
  }

  const { group, zones, prices, suggestion } = marketOf(check);
  const maxCents = /^\d+([.,]\d{1,2})?$/.test(max.trim()) ? Math.round(Number(max.trim().replace(',', '.')) * 100) : null;
  // What you can buy now: fixed prices only, as a "Bieden vanaf" amount is where bidding starts.
  const under = group && maxCents !== null ? group.items.filter(item => item.price_type !== 'MIN_BID' && item.price_cents <= maxCents).sort((a, b) => a.price_cents - b.price_cents) : [];
  const fieldError = (id: string) => error?.field === id ? <p className="field-error" id={`add-${id}-error`}>{error.message}</p> : null;
  const invalid = (id: string) => error?.field === id ? { 'aria-invalid': true, 'aria-describedby': `add-${id}-error` } : {};
  const setMaxCents = (cents: number) => { setMax(String(Math.round(cents / 100))); touch(); };
  const where = !distance.trim() ? t.everywhere : postcode.trim() ? t.near(distance.trim(), postcode.trim().toUpperCase()) : t.nearNoPostcode(distance.trim());
  // A message needs a max to compare with; without one, deals only go to the dashboard.
  const notifying = telegram && telegramReady && maxCents !== null;
  const priced = prices.length > 0;

  return <section ref={section} className={'add-product' + (query ? ' has-query' : '')} aria-labelledby="page-title">
    <form noValidate className="add-form" onSubmit={event => { event.preventDefault(); if (query && parsePrompt(prompt).query === query) submit(); else look(prompt); }}>
      <div className="add-market">
        {current && <p id="add-swap" className="add-swap">{t.swapNote(current.config.search.query, currentMax !== null ? euro(currentMax * 100) : undefined)}</p>}
        <div className="add-search">
          <label htmlFor="add-prompt" className="visually-hidden">{t.promptLabel}</label>
          <input id="add-prompt" value={prompt} maxLength={300} placeholder={t.promptPlaceholder} autoComplete="off" disabled={working} {...invalid('query')}
            onChange={event => { setPrompt(event.target.value); touch(); }}
            onKeyDown={event => { if (event.key === 'Enter') { event.preventDefault(); look(prompt); } }} />
          <button type="button" className="track-send" aria-label={t.lookUp} disabled={working || check.state === 'loading'} onClick={() => look(prompt)}>
            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M5 12h14 M13 6l6 6-6 6" /></svg>
          </button>
        </div>
        {fieldError('query')}
        {!query && <div className="track-examples" role="group" aria-label={t.examplesLabel}>{t.examples.map(example => <button key={example} type="button" className="track-chip" onClick={() => { setPrompt(example); look(example); }}>{example}</button>)}</div>}

        {query && <div className="add-prices" aria-live="polite" aria-busy={check.state === 'loading'}>
          {check.state === 'loading' && <><p className="add-caption">{t.fetching}</p><Ruler prices={[]} scanning small /></>}
          {check.state === 'error' && <p className="add-loading">{t.failed}</p>}
          {check.state === 'done' && (group?.common ? <>
            <div className="add-caption-row"><p className="add-caption">{t.usualFor(query)}</p><p className="add-caption">{t.listings(group.items.length)}{check.result.groups.length > 1 ? ` · ${group.label}` : ''}</p></div>
            <p className="add-range">{euro(group.common.low_cents)} – {euro(group.common.high_cents)}</p>
            <p className="visually-hidden">{group.ranges.map(r => t.range(r.label, euro(r.low_cents), euro(r.high_cents))).join(', ')}.</p>
            <Ruler prices={prices} value={maxCents} onChange={setMaxCents} zones={zones} median={group.median_cents} medianLabel={cents => t.median(euro(cents))}
              pill={cents => t.yourMax(euro(cents))} label={t.slider} valueText={cents => t.yourMax(euro(cents))} />
          </> : <p className="add-loading">{group?.note || t.tooFew}</p>)}
        </div>}

        {query && <div className="add-max">
          <p className="add-count">{maxCents === null ? (priced ? t.tapHint : t.noMaxNote)
            : group ? <><strong>{t.listings(under.length)}</strong>{t.underNow(euro(maxCents))}</> : null}
            {priced && maxCents !== null && <span className="add-drag">{t.dragHint}</span>}</p>
          <div className="add-max-field">
            <label htmlFor="add-notify-max">{t.maxLabel}</label>
            <input id="add-notify-max" type="text" inputMode="decimal" value={max} placeholder={t.maxPlaceholder} {...invalid('notify-max')} onChange={event => { setMax(event.target.value); touch(); }} />
          </div>
          {fieldError('notify-max')}
          <p className="add-links">
            {/* Both move the focus to the field, because the button itself goes away. */}
            {suggestion !== null && maxCents !== suggestion * 100 && <button type="button" className="link-button" onClick={() => { setMaxCents(suggestion * 100); focusMax(); }}>{t.useSuggestion(euro(suggestion * 100))}</button>}
            {maxCents !== null && <button type="button" className="link-button" onClick={() => { setMax(''); touch(); focusMax(); }}>{t.noMax}</button>}
          </p>
        </div>}

        {under.length > 0 && <div className="add-now"><h3>{t.nowUnder}</h3><ul>{under.slice(0, 3).map(item => <li key={item.id}><strong className="price-tag">{euro(item.price_cents)}</strong><a href={item.url} target="_blank" rel="noopener noreferrer">{item.title}</a></li>)}</ul></div>}
      </div>

      {query && <div className="add-settings">
        <SettingCard doodle="pin" label={t.where} value={where} onClick={() => openSheet()} />
        {telegramReady
          ? <label className={'setting-card is-switch' + (maxCents === null ? ' is-off' : '')}><Doodle name="plane" /><span className="setting-text"><small>{t.notify}</small>{' '}<b>{maxCents === null ? t.notifyNeedsMax : notifying ? byEmail ? t.notifyEmail : t.notifyTelegram : t.notifyDashboard}</b></span>
            <input type="checkbox" role="switch" aria-label={`${t.notify}: ${byEmail ? t.emailSwitch : t.telegramSwitch}`} checked={notifying} disabled={maxCents === null} onChange={event => { setTelegram(event.target.checked); setDirty(true); }} /></label>
          : <SettingCard doodle="plane" label={t.notify} value={t.notifyDashboard} />}
        <button type="submit" id="save" className="primary add-follow" disabled={working || !online} aria-describedby={current ? 'add-swap' : undefined}>
          {working ? t.wait : current ? t.swapButton(current.config.search.query) : t.follow(query, maxCents !== null ? euro(maxCents) : undefined)}</button>
      </div>}
    </form>

    {/* The settings open as a sheet from the bottom on a phone, and as a dialog on a wider screen. */}
    <dialog ref={whereDialog} className="add-sheet" aria-labelledby="add-where-title" onCancel={event => { event.preventDefault(); closeSheet(); }} onClick={event => { if (event.target === event.currentTarget) closeSheet(); }}>
      <div className="add-sheet-body">
        <h2 id="add-where-title">{t.whereTitle}</h2>
        <div className="field"><label htmlFor="add-postcode">{t.postcode}</label><input id="add-postcode" value={postcode} maxLength={7} placeholder="1011AB" /* i18n-ignore: an example postcode */ autoComplete="postal-code" {...invalid('postcode')} onChange={event => { setPostcode(event.target.value); touch(); }} />{fieldError('postcode')}</div>
        <div className="add-distances" role="group" aria-label={t.distances}>
          {distances.map(km => <button key={km} type="button" aria-pressed={distance.trim() === km} onClick={() => { setDistance(km); touch(); }}>{t.km(km)}</button>)}
          <button type="button" aria-pressed={!distance.trim()} onClick={() => { setDistance(''); touch(); }}>{t.everywhere}</button>
        </div>
        <div className="field"><label htmlFor="add-distance">{t.distance}</label><input id="add-distance" type="text" inputMode="decimal" value={distance} placeholder={t.everywhere} {...invalid('distance')} onChange={event => { setDistance(event.target.value); touch(); }} />{fieldError('distance')}</div>
        <button type="button" className="primary" onClick={closeSheet}>{t.done}</button>
      </div>
    </dialog>
  </section>;
}
