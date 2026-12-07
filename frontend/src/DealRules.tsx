import { Fragment, useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { APIError } from './api';
import { useT } from './i18n';
import { useFormat } from './i18n/format';
import { goodZone } from './Overview';
import { Ruler } from './Ruler';
import type { API, DealRules as Rules, DealRulesTrial, DealRulesView, Session, Trial } from './types';

// Dealregels (admins only, like Scrapers; .impeccable/mockups/dealregels-schets.html):
// the rules that turn listings into deals, the same for every product. Every
// change is tried at once on what one product saw in the last days
// (POST /api/admin/deal-rules/try): the four figures and each rule's effect
// follow the draft. Nothing holds until "Opslaan voor iedereen", which asks
// once more with what changes per product. A word list or the accessories
// open on a page of their own; the good-deal rule opens on the ruler.

type ListKey = 'wanted' | 'damage' | 'rental';
type Open = null | ListKey | 'accessories';
type RuleKey = keyof Rules;
const ruleKeys: RuleKey[] = ['bid_from', 'fake_price_cents', 'compare', 'min_comparables', 'good_deal_percent', 'too_good_percent', 'accessories_off', 'accessory_words',
  'wanted', 'wanted_text', 'damage', 'rental', 'count_promoted', 'cheapest_rounds', 'fresh_minutes', 'chance_days', 'chance_offer_percent', 'chance_floor_percent'];
const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);
// How long the page waits after a change before it tries the rules.
const TRY_AFTER = 300;
// A word of a list, as the server takes it (config.DealRules.Validate).
const WORD = /^[\p{L}\p{N}][\p{L}\p{N} '’&.+-]*$/u, MAX_WORDS = 100;

// NumberInput keeps what is being typed until it is a whole number in range;
// only then the rule changes.
function NumberInput({ value, min, max, onChange, label, unit, prefix, disabled }: {
  value: number; min: number; max: number; onChange: (value: number) => void; label: string; unit?: string; prefix?: string; disabled?: boolean;
}) {
  const [text, setText] = useState(String(value));
  const [shown, setShown] = useState(value);
  if (shown !== value) { setShown(value); setText(String(value)); }
  const n = Number(text);
  const invalid = text.trim() === '' || !Number.isInteger(n) || n < min || n > max;
  return <span className="rule-number">
    {prefix && <span aria-hidden="true">{prefix}</span>}
    <input type="number" inputMode="numeric" min={min} max={max} step={1} value={text} aria-label={label} aria-invalid={invalid || undefined} disabled={disabled}
      onChange={event => { setText(event.target.value); const v = Number(event.target.value); if (event.target.value.trim() !== '' && Number.isInteger(v) && v >= min && v <= max) onChange(v); }}
      onBlur={() => { if (invalid) setText(String(value)); }} />
    {unit && <span aria-hidden="true">{unit}</span>}
  </span>;
}

function Choice<T extends string | boolean>({ label, options, value, onChange, disabled }: {
  label: string; options: { value: T; label: string; off?: boolean; title?: string }[]; value: T; onChange: (value: T) => void; disabled?: boolean;
}) {
  return <span className="rule-choice" role="group" aria-label={label}>{options.map(option =>
    <button key={String(option.value) + option.label} type="button" aria-pressed={option.value === value} disabled={disabled || option.off} title={option.title} onClick={() => onChange(option.value)}>{option.label}</button>)}</span>;
}

// The effect of a rule as a short bar and a number; good effects in orange.
function Effect({ count, of, text, good }: { count?: number; of: number; text: string; good?: boolean }) {
  const width = count !== undefined && of > 0 ? Math.max(count > 0 ? 3 : 0, Math.min(64, Math.round(count / of * 64 * 3))) : 0;
  return <span className={'rule-effect' + (good ? ' is-good' : '')}>{width > 0 && <i aria-hidden="true" style={{ width }} />}{text}</span>;
}

export function DealRules({ api, online, session, roleLost }: { api: API; online: boolean; session: Session | null; roleLost?: () => void }) {
  const { dealRules: t } = useT(), format = useFormat();
  const [view, setView] = useState<DealRulesView | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [draft, setDraft] = useState<Rules | null>(null);
  const [product, setProduct] = useState('');
  const [trial, setTrial] = useState<DealRulesTrial | null>(null);
  const [trying, setTrying] = useState(false);
  // null: the last trial worked; else why it didn't ("" when the server didn't say).
  const [tryError, setTryError] = useState<string | null>(null);
  const [confirmOpen, setConfirmOpen] = useState(false);
  const [wordError, setWordError] = useState('');
  const [open, setOpen] = useState<Open>(null);
  const [picked, setPicked] = useState('');
  const [newWord, setNewWord] = useState('');
  const [note, setNote] = useState('');
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);
  const panel = useRef<HTMLDialogElement>(null), confirm = useRef<HTMLDialogElement>(null);
  const status = useRef<HTMLDivElement>(null), heading = useRef<HTMLHeadingElement>(null), cameFrom = useRef<HTMLElement | null>(null);
  const section = useRef<HTMLElement>(null), backTo = useRef('');
  const panelStart = useRef(0);

  const refused = useCallback((failure: unknown) => {
    if (failure instanceof APIError && failure.body.code === 'web.admin_only') { setView(null); roleLost?.(); return true; }
    return false;
  }, [roleLost]);
  // A reload keeps the changes made here: on top of the rules that hold now,
  // so a save by someone else in between stays where this page didn't touch it.
  const viewRef = useRef<DealRulesView | null>(null);
  const load = useCallback(async () => {
    try {
      const answer = await api<DealRulesView>('/api/admin/deal-rules');
      const before = viewRef.current?.rules;
      viewRef.current = answer;
      setView(answer); setLoadError(null);
      setDraft(current => {
        if (!current || !before) return answer.rules;
        const mine = ruleKeys.filter(key => !same(before[key], current[key]));
        return Object.fromEntries(ruleKeys.map(key => [key, mine.includes(key) ? current[key] : answer.rules[key]])) as unknown as Rules;
      });
      setProduct(current => answer.products.some(p => p.id === current) ? current : answer.products[0]?.id ?? '');
    } catch (failure) {
      refused(failure);
      setLoadError(failure instanceof APIError ? failure.message : '');
    }
  }, [api, refused]);
  const loadRef = useRef(load);
  loadRef.current = load;
  // A new session (another account signed in) loads again; the same one coming back to the window doesn't need to.
  const who = `${session?.account?.email ?? ''}:${session?.account?.role ?? ''}`;
  useEffect(() => { void load(); }, [load, who]);

  // Every change is tried after a short pause, one trial at a time: a trial
  // reads a lot, so changes made while one runs wait for it and go as one.
  // Only the answer for the newest draft is shown; until it comes the page
  // says it is testing, and saving waits.
  const latest = useRef<{ product: string; rules: Rules } | null>(null);
  const wanted = useRef<{ product: string; rules: Rules } | null>(null), running = useRef(false);
  const tryNext = useCallback(() => {
    const next = wanted.current;
    if (running.current || !next) return;
    wanted.current = null; running.current = true;
    const current = () => same(next, latest.current);
    api<DealRulesTrial>('/api/admin/deal-rules/try', 'POST', next)
      .then(answer => { if (current()) { setTrial(answer); setTryError(null); setTrying(false); } })
      .catch(failure => {
        if (!current() || refused(failure)) return;
        setTrial(null); setTrying(false);
        setTryError(failure instanceof APIError && failure.message ? failure.message : '');
        // The product is gone: load the list again, which picks another.
        if (failure instanceof APIError && failure.status === 404) void loadRef.current();
      })
      .finally(() => { running.current = false; tryNext(); });
  }, [api, refused]);
  useEffect(() => {
    if (!view || !draft || !product) return;
    latest.current = { product, rules: draft };
    setTrying(true);
    const timer = setTimeout(() => { wanted.current = { product, rules: draft }; tryNext(); }, TRY_AFTER);
    return () => clearTimeout(timer);
  }, [view, draft, product, tryNext]);

  const changed = useMemo(() => view && draft ? ruleKeys.filter(key => !same(view.rules[key], draft[key])) : [], [view, draft]);
  const set = <K extends RuleKey>(key: K, value: Rules[K]) => { setNote(''); setDraft(current => current && { ...current, [key]: value }); };

  // A word list or the accessories open on their own page; going back puts
  // the focus on the row they came from.
  const openList = (which: Exclude<Open, null>) => { backTo.current = which; setOpen(which); setPicked(''); setNewWord(''); };
  const closeList = () => { setOpen(null); };
  useEffect(() => {
    if (open) heading.current?.focus();
    else if (backTo.current) { section.current?.querySelector<HTMLElement>(`[data-rule="${backTo.current}"]`)?.focus(); backTo.current = ''; }
  }, [open]);

  if (!view || !draft) {
    return <section className="deal-rules" aria-label={t.label} aria-busy={loadError === null}>
      {loadError === null ? <p role="status" className="field-note">{t.loading}</p> : <div className="users-failed">
        <p role="alert">{t.failed}{loadError && <> {loadError}</>}</p>
        <button type="button" className="secondary" onClick={() => { setLoadError(null); void load(); }}>{t.retry}</button>
      </div>}
    </section>;
  }

  const after: Trial | undefined = trial?.product === product ? trial.after : undefined;
  const before: Trial | undefined = trial?.product === product ? trial.before : undefined;
  const effects = after?.effects ?? {};
  const seen = after?.seen ?? 0;
  const perDay = (n: number) => n.toLocaleString(format.locale, { maximumFractionDigits: n < 10 ? 1 : 0 });
  const r = t.rules, e = t.effects;
  const isChanged = (...keys: RuleKey[]) => keys.some(key => changed.includes(key));
  const row = (keys: RuleKey[], name: ReactNode, control: ReactNode, effect: ReactNode, opens?: Exclude<Open, null> | 'panel') =>
    <li className={'rule' + (isChanged(...keys) ? ' is-changed' : '')}>
      <span className="rule-name">{opens ? <button type="button" className="link-button" aria-label={t.open(String(name))} data-rule={opens}
        onClick={event => opens === 'panel' ? openPanel(event.currentTarget) : openList(opens)}>{name}</button> : name}</span>
      <span className="rule-value">{control}</span>
      {effect}
      <span className="rule-chevron" aria-hidden="true">{opens ? '›' : ''}</span>
    </li>;

  function openPanel(from: HTMLElement) {
    cameFrom.current = from;
    panelStart.current = draft!.good_deal_percent;
    if (panel.current && !panel.current.open) panel.current.showModal();
  }
  function closePanel(keep: boolean) {
    if (!keep) set('good_deal_percent', panelStart.current);
    panel.current?.close();
    cameFrom.current?.focus();
  }
  function openConfirm() {
    setError('');
    if (confirm.current && !confirm.current.open) confirm.current.showModal();
    setConfirmOpen(true);
  }
  function closeConfirm() {
    confirm.current?.close();
    setConfirmOpen(false);
  }
  async function save() {
    setSaving(true); setError('');
    try {
      const answer = await api<DealRulesView>('/api/admin/deal-rules', 'PUT', { version: view!.version, rules: draft });
      viewRef.current = answer;
      setView(answer); setDraft(answer.rules); setNote(t.save.saved);
      closeConfirm();
      status.current?.focus();
    } catch (failure) {
      if (refused(failure)) return;
      setError(failure instanceof APIError && failure.message ? failure.message : t.save.failed);
      // Someone else saved meanwhile: show what holds now, with this page's changes on top.
      if (failure instanceof APIError && failure.status === 409) await load();
    } finally { setSaving(false); }
  }

  // A rule's value in words, for the confirmation.
  const describe = (key: RuleKey, rules: Rules): string => {
    switch (key) {
      case 'bid_from': return rules.bid_from ? `${r.fixed} + ${r.bidFromOption}` : r.fixed;
      case 'fake_price_cents': return format.euro(rules.fake_price_cents);
      case 'compare': return rules.compare === 'model' ? r.model : r.exact;
      case 'count_promoted': return rules.count_promoted ? r.count : r.dontCount;
      case 'cheapest_rounds': return rules.cheapest_rounds ? r.on : r.off;
      case 'fresh_minutes': return `${rules.fresh_minutes} ${t.units.minutes}`;
      case 'chance_days': return `${rules.chance_days} ${t.units.days}`;
      case 'accessories_off': return t.kinds(view!.accessories.length - rules.accessories_off.length, view!.accessories.length);
      case 'wanted': case 'wanted_text': case 'damage': case 'rental': case 'accessory_words': {
        // The words that went or came, against the rules that hold.
        const was = view!.rules[key], now = rules[key];
        if (rules === view!.rules) return t.words(was.length);
        return [...now.filter(w => !was.includes(w)).map(w => `+${w}`), ...was.filter(w => !now.includes(w)).map(w => `−${w}`)].join(' · ') || t.words(now.length);
      }
      case 'min_comparables': return String(rules.min_comparables);
      default: return `${rules[key]}%`;
    }
  };
  const ruleName: Record<RuleKey, string> = {
    bid_from: r.bidFrom, fake_price_cents: r.fakePrice, compare: r.compare, min_comparables: r.minComparables, good_deal_percent: r.goodDeal,
    too_good_percent: r.tooGood, count_promoted: r.promoted, fresh_minutes: r.fresh, cheapest_rounds: r.cheapest, wanted: r.wanted, damage: r.damage,
    wanted_text: `${r.wanted} · ${t.inText}`, rental: r.rental, accessories_off: r.accessories, accessory_words: t.extraWords, chance_days: r.chanceDays, chance_offer_percent: r.offer, chance_floor_percent: `${r.offer} · ${r.floor}`,
  };

  // One word list: each word with what it left out, the titles it left out, and a field to add one.
  const wordList = (list: ListKey | 'wanted_text' | 'accessory_words', words: string[]) => {
    const hits = after?.words[list] ?? {};
    return <>
      <ul className="rule-words" role="list">{words.map(word => <li key={word} className={picked === `${list}:${word}` ? 'is-picked' : undefined}>
        <button type="button" className="rule-word" aria-pressed={picked === `${list}:${word}`} onClick={() => setPicked(`${list}:${word}`)}>{word}</button>
        <span className={'rule-hits' + ((hits[word] ?? 0) > 0 ? ' has-hits' : '')}>{t.hits(hits[word] ?? 0)}</span>
        <button type="button" className="rule-remove" aria-label={t.remove(word)} onClick={event => {
          set(list, words.filter(w => w !== word));
          event.currentTarget.closest('ul')?.parentElement?.querySelector<HTMLInputElement>(`#rule-add-${list}`)?.focus();
        }}>×</button>
      </li>)}</ul>
      <form className="rule-add" onSubmit={event => {
        event.preventDefault();
        const word = newWord.trim().toLowerCase().replace(/\s+/g, ' ');
        if (!word) return;
        if (!WORD.test(word)) { setWordError(t.wordInvalid(word)); return; }
        if (words.length >= MAX_WORDS && !words.includes(word)) { setWordError(t.tooManyWords(MAX_WORDS)); return; }
        if (!words.includes(word)) set(list, [...words, word]);
        setNewWord(''); setWordError('');
      }}>
        <input id={`rule-add-${list}`} type="text" value={newWord} maxLength={60} aria-label={t.addWord} placeholder={t.addWord} aria-invalid={!!wordError || undefined}
          aria-describedby={wordError ? `rule-add-error-${list}` : undefined} onChange={event => { setNewWord(event.target.value); setWordError(''); }} />
        <button type="submit" className="secondary" disabled={!newWord.trim()}>{t.add}</button>
      </form>
      {wordError && <p id={`rule-add-error-${list}`} role="alert" className="field-error">{wordError}</p>}
    </>;
  };
  const examples = (key: string, title: string) => {
    const shown = after?.examples[key] ?? [];
    return <section className="rule-examples" aria-label={title}>
      <h4>{title}</h4>
      {shown.length ? <ul role="list">{shown.map(listing => <li key={listing.id}>
        <a href={listing.url} target="_blank" rel="noopener noreferrer">{listing.title}</a>
        <span>{format.euro(listing.price_cents)}</span>
      </li>)}</ul> : <p className="empty-note">{t.noneLeftOut}</p>}
    </section>;
  };
  // The word or kind whose titles show: the one picked, else the one that left out most.
  const busiest = (list: string, words: string[]) => {
    if (picked.startsWith(list + ':')) return picked.slice(list.length + 1);
    const hits = after?.words[list] ?? {};
    return words.reduce((best, word) => (hits[word] ?? 0) > (hits[best] ?? -1) ? word : best, words[0] ?? '');
  };

  const figures = <dl className="overview-stats rules-stats">
    <div><dt>{t.figures.seen}</dt><dd className="overview-stat-value">{after ? after.seen : '–'}</dd></div>
    <div><dt>{t.figures.product}</dt><dd className="overview-stat-value">{after ? after.product : '–'}</dd></div>
    <div><dt>{t.figures.priced}</dt><dd className="overview-stat-value">{after ? after.priced : '–'}{after && before && before.priced !== after.priced && <span> {t.figures.was(String(before.priced))}</span>}</dd></div>
    <div className="is-deals"><dt>{t.figures.perDay}</dt><dd className="overview-stat-value">{after ? perDay(after.per_day) : '–'}{after && before && before.per_day !== after.per_day && <span> {t.figures.was(perDay(before.per_day))}</span>}</dd></div>
  </dl>;

  const productPicker = <p className="rules-tested">
    {view.products.length > 0 ? <>
      <label>{t.testedOn} <select value={product} aria-label={t.product} onChange={event => setProduct(event.target.value)}>
        {view.products.map(p => <option key={p.id} value={p.id}>{t.productOption(p.query, p.email, p.listings)}</option>)}
      </select></label>
      <span> · {t.lastDays(Math.round(after?.days ?? 7))}</span>
      <span role="status" className="rules-trying">{trying ? t.trying : tryError !== null ? `${t.tryFailed}${tryError && ` ${tryError}`}` : ''}</span>
    </> : t.noProducts}
  </p>;

  const accessoriesOn = view.accessories.length - draft.accessories_off.length;
  // A kind a newer server knows and these texts don't yet keeps its key.
  const kindName = (kind: string) => (t.kindNames as Record<string, string>)[kind] ?? kind;
  const main = <>
    {productPicker}
    {figures}
    <h3 className="rules-heading" id="rules-price">{t.sections.price}</h3>
    <ul className="rules-list" role="list" aria-labelledby="rules-price">
      {row(['bid_from'], r.bidFrom, <Choice<string> label={r.bidFrom} value={draft.bid_from ? 'both' : 'fixed'} onChange={value => set('bid_from', value === 'both')}
        options={[{ value: 'fixed', label: r.fixed }, { value: 'both', label: `${r.fixed} + ${r.bidFromOption}` }, { value: 'bids', label: r.bids, off: true, title: r.bidsOff }]} />,
        <Effect count={effects.bid_from} of={seen} good={draft.bid_from} text={after ? draft.bid_from ? e.counted(effects.bid_from ?? 0) : e.notCounted(effects.bid_from ?? 0) : ''} />)}
      {row(['fake_price_cents'], r.fakePrice, <><NumberInput label={r.fakePrice} prefix={t.units.euro} value={Math.round(draft.fake_price_cents / 100)} min={0} max={1000} onChange={v => set('fake_price_cents', v * 100)} /> <em>{r.fakePriceNote}</em></>,
        <Effect count={effects.fake_price} of={seen} text={after ? e.gone(effects.fake_price ?? 0) : ''} />)}
    </ul>
    <h3 className="rules-heading" id="rules-market">{t.sections.market}</h3>
    <ul className="rules-list" role="list" aria-labelledby="rules-market">
      {row(['compare'], r.compare, <Choice<string> label={r.compare} value={draft.compare} onChange={value => set('compare', value as Rules['compare'])}
        options={[{ value: 'exact', label: r.exact }, { value: 'model', label: r.model }]} />,
        <Effect of={seen} text={after ? e.groups(effects.groups ?? 0) : ''} />)}
      {row(['min_comparables'], r.minComparables, <NumberInput label={r.minComparables} value={draft.min_comparables} min={2} max={50} onChange={v => set('min_comparables', v)} />,
        <Effect of={seen} text={after ? e.enough(effects.groups_enough ?? 0, effects.groups ?? 0) : ''} />)}
      {row(['good_deal_percent'], r.goodDeal, <><NumberInput label={r.goodDeal} unit={t.units.percent} value={draft.good_deal_percent} min={1} max={Math.min(60, 99 - draft.too_good_percent)} onChange={v => set('good_deal_percent', v)} /> <em>{r.underMarket}</em></>,
        <Effect count={effects.good_deal} of={seen} good text={after ? e.found(effects.good_deal ?? 0) : ''} />, 'panel')}
      {row(['too_good_percent'], r.tooGood, <><NumberInput label={r.tooGood} unit={t.units.percent} value={draft.too_good_percent} min={0} max={99 - draft.good_deal_percent} onChange={v => set('too_good_percent', v)} /> <em>{r.ofMarket}</em></>,
        <Effect count={effects.too_good} of={seen} text={after ? e.review(effects.too_good ?? 0) : ''} />)}
    </ul>
    <div className="rules-columns">
      <div>
        <h3 className="rules-heading" id="rules-out">{t.sections.leaveOut}</h3>
        <ul className="rules-list" role="list" aria-labelledby="rules-out">
          {row(['accessories_off', 'accessory_words'], r.accessories, <span className="rule-plain">{t.kinds(accessoriesOn, view.accessories.length)}</span>,
            <Effect count={effects.accessories} of={seen} text={after ? e.gone(effects.accessories ?? 0) : ''} />, 'accessories')}
          {(['wanted', 'damage', 'rental'] as const).map(list => <Fragment key={list}>{row(list === 'wanted' ? ['wanted', 'wanted_text'] : [list], r[list], <span className="rule-plain">{t.words(draft[list].length + (list === 'wanted' ? draft.wanted_text.length : 0))}</span>,
            <Effect count={effects[list]} of={seen} text={after ? e.gone(effects[list] ?? 0) : ''} />, list)}</Fragment>)}
          {row(['count_promoted'], r.promoted, <Choice<boolean> label={r.promoted} value={draft.count_promoted} onChange={v => set('count_promoted', v)} options={[{ value: true, label: r.count }, { value: false, label: r.dontCount }]} />,
            <Effect count={effects.promoted} of={seen} text={after ? e.listings(effects.promoted ?? 0) : ''} />)}
        </ul>
      </div>
      <div>
        <h3 className="rules-heading" id="rules-search">{t.sections.search}</h3>
        <ul className="rules-list" role="list" aria-labelledby="rules-search">
          {row(['cheapest_rounds'], r.cheapest, <Choice<boolean> label={r.cheapest} value={draft.cheapest_rounds} onChange={v => set('cheapest_rounds', v)} options={[{ value: true, label: r.on }, { value: false, label: r.off }]} />, <span className="rule-effect" />)}
          {row(['fresh_minutes'], r.fresh, <><em>{r.freshNote}</em> <NumberInput label={r.fresh} unit={t.units.minutes} value={draft.fresh_minutes} min={5} max={1440} onChange={v => set('fresh_minutes', v)} /></>,
            <Effect of={seen} text={after ? e.forSale(effects.fresh ?? 0) : ''} />)}
        </ul>
        <h3 className="rules-heading" id="rules-chance">{t.sections.chance}</h3>
        <ul className="rules-list" role="list" aria-labelledby="rules-chance">
          {row(['chance_days'], r.chanceDays, <NumberInput label={r.chanceDays} unit={t.units.days} value={draft.chance_days} min={1} max={90} onChange={v => set('chance_days', v)} />,
            <Effect of={seen} text={after ? e.chances(effects.chance ?? 0) : ''} />)}
          {row(['chance_offer_percent', 'chance_floor_percent'], r.offer, <>
            <NumberInput label={`${r.offer} ${r.offerUnder}`} unit={t.units.percent} value={draft.chance_offer_percent} min={1} max={Math.min(50, 100 - draft.chance_floor_percent)} onChange={v => set('chance_offer_percent', v)} /> <em>{r.offerUnder}, {r.floor}</em>{' '}
            <NumberInput label={`${r.offer} ${r.floor}`} unit={t.units.percent} value={draft.chance_floor_percent} min={30} max={100 - draft.chance_offer_percent} onChange={v => set('chance_floor_percent', v)} />
          </>, <span className="rule-effect" />)}
        </ul>
      </div>
    </div>
    {view.history.length > 0 && <>
      <h3 className="rules-heading" id="rules-history">{t.history.title}</h3>
      <ul className="rules-history" role="list" aria-labelledby="rules-history">
        {view.history.map((save, index) => <li key={save.id}>
          <span>{format.time(save.saved_ms)} · {t.history.by(save.email)}</span>
          {index > 0 && <button type="button" className="link-button" onClick={() => { setDraft(save.rules); setNote(t.history.restored); }}>{t.history.restore}</button>}
        </li>)}
        <li><span>{t.history.defaults}</span>{!same(draft, view.defaults) && <button type="button" className="link-button" onClick={() => { setDraft(view.defaults); setNote(t.history.restored); }}>{t.history.restoreDefaults}</button>}</li>
      </ul>
    </>}
  </>;

  const list = open === 'accessories' ? null : open;
  const sub = open && <>
    <button type="button" className="secondary back-link" onClick={closeList}><span aria-hidden="true">←</span> {t.back}</button>
    <h3 ref={heading} tabIndex={-1} className="rules-sub-title">{open === 'accessories' ? r.accessories : r[open]}</h3>
    <p className="muted">{t.wordsNote[open]}</p>
    {list === 'wanted' && <h4 className="rules-heading">{t.inTitle}</h4>}
    {list && <>{wordList(list, draft[list])}{draft[list].length > 0 && !picked.startsWith('wanted_text:') && examples(`${list}:${busiest(list, draft[list])}`, t.leftOutBy(busiest(list, draft[list])))}</>}
    {list === 'wanted' && <>
      <h4 className="rules-heading">{t.inText}</h4>
      {wordList('wanted_text', draft.wanted_text)}
      {picked.startsWith('wanted_text:') && examples(picked, t.leftOutBy(picked.slice(12)))}
    </>}
    {open === 'accessories' && <>
      <ul className="rule-kinds" role="list">{view.accessories.map(kind => {
        const on = !draft.accessories_off.includes(kind), name = kindName(kind);
        return <li key={kind} className={picked === `accessories:${kind}` ? 'is-picked' : undefined}>
          <button type="button" className="rule-word" aria-pressed={picked === `accessories:${kind}`} onClick={() => setPicked(`accessories:${kind}`)}>{name}</button>
          <span className={'rule-hits' + ((after?.kinds[kind] ?? 0) > 0 ? ' has-hits' : '')}>{t.hits(after?.kinds[kind] ?? 0)}</span>
          <input type="checkbox" role="switch" checked={on} aria-label={t.kindSwitch(name)}
            onChange={event => set('accessories_off', event.target.checked ? draft.accessories_off.filter(k => k !== kind) : [...draft.accessories_off, kind])} />
        </li>;
      })}</ul>
      {picked.startsWith('accessories:') && examples(picked, t.leftOutBy(kindName(picked.slice(12))))}
      <h4 className="rules-heading">{t.extraWords}</h4>
      {wordList('accessory_words', draft.accessory_words)}
      {picked.startsWith('accessory_words:') && examples(picked, t.leftOutBy(picked.slice(16)))}
    </>}
  </>;

  const market = after?.market ?? null;
  const zone = market ? goodZone(market.median_cents, market.prices, draft.good_deal_percent, draft.too_good_percent) : null;
  const panelView = <dialog ref={panel} className="add-sheet rules-panel" aria-labelledby="rules-panel-title" onCancel={event => { event.preventDefault(); closePanel(false); }}>
    <div className="add-sheet-body">
      <h2 id="rules-panel-title">{t.panel.title}</h2>
      <p className="muted">{market ? t.panel.group(market.prices.length) : t.panel.noGroup}</p>
      <p className="rules-big">{draft.good_deal_percent}% <span>{r.underMarket}</span></p>
      <input type="range" min={1} max={Math.min(60, 99 - draft.too_good_percent)} value={draft.good_deal_percent} aria-label={t.panel.slider} onChange={event => set('good_deal_percent', Number(event.target.value))} />
      {market && <Ruler prices={market.prices} median={market.median_cents} medianLabel={cents => t.panel.market(format.euro(cents))}
        zones={zone ? [{ ...zone, label: t.panel.zone, kind: 'good' }] : []} small />}
      <dl className="overview-stats rules-panel-stats">
        <div><dt>{t.panel.perDay}</dt><dd className="overview-stat-value">{before && after ? `${perDay(before.per_day)} → ${perDay(after.per_day)}` : '–'}</dd></div>
        <div><dt>{t.panel.all}</dt><dd className="overview-stat-value">{trial ? `${perDay(trial.products.reduce((sum, p) => sum + p.before, 0))} → ${perDay(trial.products.reduce((sum, p) => sum + p.after, 0))}` : '–'}</dd></div>
      </dl>
      {trial && trial.changes.new.length + trial.changes.gone.length === 0 && <p className="empty-note">{t.panel.noChange}</p>}
      {trial && ([['new', t.panel.newDeals], ['gone', t.panel.goneDeals]] as const).map(([kind, title]) => trial.changes[kind].length > 0 && <section key={kind} className="rule-examples" aria-label={title}>
        <h4>{title}</h4>
        <ul role="list">{trial.changes[kind].map(listing => <li key={listing.id}><span className="rule-price">{format.euro(listing.price_cents)}</span><a href={listing.url} target="_blank" rel="noopener noreferrer">{listing.title}</a></li>)}</ul>
      </section>)}
      <div className="rules-panel-actions">
        <button type="button" className="secondary" onClick={() => closePanel(false)}>{t.panel.cancel}</button>
        <button type="button" className="primary" onClick={() => closePanel(true)}>{t.panel.use(draft.good_deal_percent)}</button>
      </div>
    </div>
  </dialog>;

  const confirmView = <dialog ref={confirm} className="add-sheet rules-confirm" aria-labelledby="rules-confirm-title" onCancel={event => { event.preventDefault(); closeConfirm(); }} onClose={() => setConfirmOpen(false)}>
    <div className="add-sheet-body">
      <h2 id="rules-confirm-title">{t.save.title(changed.length)}</h2>
      <ul className="rules-diff" role="list">{changed.map(key => <li key={key}><span>{ruleName[key]}</span><span>{describe(key, view.rules)} <span aria-hidden="true">→</span> <b>{describe(key, draft)}</b></span></li>)}</ul>
      {trial && trial.products.length > 0 && <ul className="rules-diff" role="list">{trial.products.map(p => <li key={p.id}><span>{p.query}</span><span>{perDay(p.before)} <span aria-hidden="true">→</span> <b>{t.save.perProduct(perDay(p.after))}</b></span></li>)}</ul>}
      {error && <p role="alert" className="users-error">{error}</p>}
      {trying && <p role="status" className="field-note">{t.trying}</p>}
      <button type="button" className="primary" disabled={saving || trying || !online || changed.length === 0} onClick={() => void save()}>{saving ? t.save.saving : t.save.confirm}</button>
      <button type="button" className="secondary" onClick={closeConfirm}>{t.save.cancel}</button>
    </div>
  </dialog>;

  return <section ref={section} className={'deal-rules' + (changed.length ? ' has-changes' : '')} aria-label={t.label}>
    <div ref={status} role="status" tabIndex={-1}>{note && <p className="users-note">{note}</p>}</div>
    {error && !confirmOpen && <p role="alert" className="users-error">{error}</p>}
    {sub || main}
    {changed.length > 0 && <div className="rules-save" role="region" aria-label={t.save.changes(changed.length)}>
      <span className="rules-save-what"><b>{t.save.changes(changed.length)}</b>{after && before && <> · {t.save.perDay} {perDay(before.per_day)} <span aria-hidden="true">→</span> <em>{perDay(after.per_day)}</em></>}</span>
      <button type="button" className="secondary" onClick={() => { setDraft(view.rules); setNote(''); setError(''); }}>{t.save.reset}</button>
      <button type="button" className="primary" disabled={!online} onClick={openConfirm}>{t.save.open}</button>
    </div>}
    {panelView}
    {confirmView}
  </section>;
}
