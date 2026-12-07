import { useEffect, useRef, useState, type RefObject } from 'react';
import { runPriceCheck } from './api';
import { marketOf, parsePrompt, type Check, type PriceCheck } from './AddProduct';
import { Doodle } from './doodles';
import { FieldError, fromDraft, toDraft } from './fields';
import { useT } from './i18n';
import { useFormat } from './i18n/format';
import { TrackBox } from './Landing';
import { PeekingEyes } from './Lookout';
import { Ruler } from './Ruler';
import type { API, Config, DashboardView } from './types';

// The dashboard of an account without products (.impeccable/mockups/onboarding-schets.html):
// three questions, one at a time, inside the app. What you look for (the eyes
// peek over the box), what it may cost (the market on the ruler, your max as
// the eyes) and how far away (the pin, with the area it searches). Then the
// product is followed, and the dashboard asks about Telegram as after any new
// product. Product toevoegen stays the way to add every product after it.
type Step = 1 | 2 | 3;
const distances = ['10', '25', '50'] as const;
// The area around the pin per distance, in the drawing's units; Heel Nederland fills it.
const areas: Record<string, number> = { 10: 30, 25: 52, 50: 78, '': 220 };
// Listings around the pin (at 150,80): inside the area they turn ink.
const spots = [[118, 58], [176, 102], [96, 108], [205, 52], [62, 74], [240, 120], [150, 30], [34, 128], [268, 34], [212, 146], [84, 24], [128, 140], [258, 84], [40, 36]] as const;

export function FirstProduct({ api, data, working, online, heading, ideas, create }: {
  api: API; data: DashboardView; working: boolean; online: boolean;
  heading: RefObject<HTMLHeadingElement | null>; ideas: string[];
  create: (config: Config) => void;
}) {
  const t = useT().first, { euro } = useFormat();
  const [step, setStep] = useState<Step>(1);
  const [query, setQuery] = useState('');
  // What was typed in the first box, so going back finds it there again.
  const [typed, setTyped] = useState('');
  const [max, setMax] = useState('');
  const [check, setCheck] = useState<Check>({ state: 'idle' });
  const [postcode, setPostcode] = useState('');
  const [distance, setDistance] = useState('');
  const [error, setError] = useState<FieldError | null>(null);
  // A max typed or dragged is the user's; until then the suggestion fills it in.
  const chosen = useRef(false);
  const sequence = useRef(0);
  const shown = useRef(step);

  // Each step arrives at its question. The first one only takes the focus when
  // nothing has it, as when the dashboard's loading heading made way for it.
  useEffect(() => {
    const moved = shown.current !== step;
    shown.current = step;
    const active = document.activeElement;
    if (moved || !active || active === document.body) heading.current?.focus({ preventScroll: true });
  }, [step]);
  useEffect(() => () => { sequence.current++; }, []);
  // A field with an error gets the focus.
  useEffect(() => {
    const id = error?.field === 'notify-max' ? 'first-max' : error?.field === 'postcode' ? 'first-postcode' : error?.field === 'query' ? 'first-prompt' : null;
    if (id) document.getElementById(id)?.focus();
  }, [error]);

  function ask(prompt: string) {
    const parsed = parsePrompt(prompt);
    setTyped(prompt);
    // "onder €300" alone names no product.
    if (!parsed.query) { setError(new FieldError('query', t.box.empty)); return; }
    setQuery(parsed.query); setError(null);
    if (parsed.max) { setMax(parsed.max); chosen.current = true; }
    else if (parsed.query !== query) { setMax(''); chosen.current = false; }
    setStep(2);
    if (parsed.query === query && check.state !== 'error') return;
    // One explicit search by a scraper, while the next question is asked.
    const run = ++sequence.current;
    setCheck({ state: 'loading' });
    runPriceCheck<PriceCheck>(api, parsed.query)
      .then(result => {
        if (run !== sequence.current) return;
        setCheck({ state: 'done', result });
        const { suggestion } = marketOf({ state: 'done', result });
        if (!chosen.current && suggestion !== null) setMax(String(suggestion));
      })
      .catch(failure => { if (run === sequence.current) setCheck({ state: 'error', message: failure instanceof Error ? failure.message : '' }); });
  }

  const maxText = max.trim().replace(',', '.');
  const maxCents = /^\d{1,6}(\.\d{1,2})?$/.test(maxText) && Number(maxText) > 0 ? Math.round(Number(maxText) * 100) : null;
  function price() {
    if (maxText && maxCents === null) { setError(new FieldError('notify-max', t.maxError)); return; }
    // Moving on settles the max, empty too: a suggestion that arrives later doesn't fill it in.
    chosen.current = true;
    setError(null); setStep(3);
  }

  function start() {
    if (working || !online) return;
    const draft = toDraft(data.defaults);
    Object.assign(draft, { query, 'notify-max': maxText, postcode: distance ? postcode.trim() : '', distance, 'notifications-enabled': data.telegram.ready && maxCents !== null });
    try {
      const config = fromDraft(data.defaults, draft, data.telegram.ready);
      config.monitor.enabled = false;
      create(config);
    } catch (failure) {
      if (!(failure instanceof FieldError)) throw failure;
      // The max is step 2's: go back to it. Anything else this step can't show says so above the button.
      if (failure.field === 'notify-max') setStep(2);
      const field = ['notify-max', 'postcode', 'distance'].includes(failure.field) ? failure.field : 'start';
      setError(new FieldError(field, failure.field === 'postcode' ? t.postcodeError : failure.message));
    }
  }

  const { group, zones, prices } = marketOf(check);
  // "Nu onder je max": fixed prices only, as a "Bieden vanaf" amount is where bidding starts.
  const under = maxCents === null || !group?.common ? 0 : group.items.filter(item => item.price_type !== 'MIN_BID' && item.price_cents <= maxCents).length;
  const fieldError = (id: string) => error?.field === id ? <p className="field-error" id={`first-${id}-error`} role="alert">{error.message}</p> : null;
  const invalid = (id: string) => error?.field === id ? { 'aria-invalid': true, 'aria-describedby': `first-${id}-error` } : {};
  const radius = areas[distance];

  return <section className="first-product" aria-labelledby="page-title">
    <div className="first-head">
      {step > 1 ? <button type="button" className="first-back" aria-label={t.back} onClick={() => { setError(null); setStep(step === 3 ? 2 : 1); }}><span aria-hidden="true">←</span></button> : <span className="first-back" />}
      <span className="first-dashes" aria-hidden="true">{[1, 2, 3].map(n => <i key={n} className={n <= step ? 'is-done' : undefined} />)}</span>
    </div>
    {/* The step is read with the question, when the focus arrives at it. */}
    <h2 id="page-title" ref={heading} tabIndex={-1}><span className="visually-hidden">{t.steps(step)}:</span>{' '}{step === 1 ? t.what : step === 2 ? t.price : t.where}</h2>

    {step === 1 && <div className="first-ask overview-peek">
      <span className="overview-peek-eyes"><PeekingEyes /></span>
      <TrackBox id="first-prompt" copy={{ ...t.box, examples: [] }} examples={false} typing={ideas} busy={working} initial={typed} submit={ask} />
      {fieldError('query')}
    </div>}

    {step === 2 && <form className="first-price" noValidate onSubmit={event => { event.preventDefault(); price(); }}>
      <div className="first-amount">
        <label htmlFor="first-max" className="visually-hidden">{t.maxLabel}</label>
        <span aria-hidden="true">€</span>
        <input id="first-max" type="text" inputMode="decimal" autoComplete="off" value={max} placeholder="—" {...invalid('notify-max')}
          onChange={event => { setMax(event.target.value); chosen.current = true; setError(null); }} />
      </div>
      {fieldError('notify-max')}
      {/* Only the check's outcome is announced; the count follows every keystroke and drag. */}
      <p className="first-count">{group?.common && maxCents !== null && <><strong>{t.under(under)}</strong> · </>}<span aria-live="polite">{check.state === 'loading' ? t.fetching : check.state === 'error' ? t.failed
        : group?.common ? t.usual(euro(group.common.low_cents), euro(group.common.high_cents))
        : check.state === 'done' ? group?.note || t.tooFew : null}</span></p>
      {(check.state === 'loading' || prices.length > 0) && <Ruler prices={prices} value={prices.length ? maxCents : null} zones={zones} scanning={check.state === 'loading'} label={t.slider} valueText={cents => euro(cents)}
        onChange={prices.length ? cents => { setMax(String(Math.round(cents / 100))); chosen.current = true; setError(null); } : undefined} />}
      <button type="submit" className="primary first-next">{t.next}</button>
    </form>}

    {step === 3 && <form className="first-where" noValidate onSubmit={event => { event.preventDefault(); start(); }}>
      <label htmlFor="first-postcode" className="visually-hidden">{t.postcode}</label>
      <input id="first-postcode" className="first-postcode" value={postcode} maxLength={7} placeholder={t.postcode} autoComplete="postal-code" {...invalid('postcode')}
        onChange={event => {
          // A first postcode means nearby: from Heel Nederland it picks 25 km, which the buttons can change.
          if (!postcode.trim() && event.target.value.trim() && distance === '') setDistance('25');
          setPostcode(event.target.value); setError(null);
        }} />
      {fieldError('postcode')}
      <div className="first-map" aria-hidden="true">
        <svg viewBox="0 0 300 160">
          <circle className="first-area" cx="150" cy="80" r={radius} style={{ r: radius }} />
          {spots.map(([x, y]) => <path key={`${x}-${y}`} className={'first-spot' + (Math.hypot(x - 150, y - 80) <= radius ? ' is-in' : '')} d={`M${x} ${y - 7}l5 3v8h-10v-8z`} />)}
        </svg>
        <Doodle name="pin" className="first-pin" />
      </div>
      <div className="first-distances" role="group" aria-label={t.distances}>
        {distances.map(km => <button key={km} type="button" aria-pressed={distance === km} onClick={() => { setDistance(km); setError(null); }}>{t.km(km)}</button>)}
        <button type="button" aria-pressed={distance === ''} onClick={() => { setDistance(''); setError(null); }}>{t.everywhere}</button>
      </div>
      {fieldError('distance')}
      {fieldError('start')}
      <button type="submit" className="primary first-next" disabled={working || !online}>{working ? t.wait : t.start}</button>
    </form>}
  </section>;
}
