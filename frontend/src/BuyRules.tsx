import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react';
import { APIError } from './api';
import { accountDraft, accountFrom, BuyFieldError, rebaseAccount, capsFrom, centsToEuro, days, fieldOf, hasCap, hasOwn, limits, openings, restingDraft, rulesDraft, rulesFrom, scamStops,
  type AccountDraft, type BuyerAccount, type BuyerAccountView, type BuyMode, type BuyRulesView, type Day, type Opening, type RulesDraft, type ScamStop } from './buyRulesForm';
import { useLang, useT } from './i18n';
import { useFormat } from './i18n/format';
import type { API } from './types';

// The Koopregels (#76), for admins: the editor's Koopregels tab with its own
// form, save bar and unsaved flag (never the product's #settings-form), the
// spend cap sheet that opens over it, and the Koopregels card on Profiel.
// Nothing enforces the rules yet (#78).

type Problem = { field?: string; text: string };
const adminOnly = (failure: unknown) => failure instanceof APIError && failure.status === 403 && failure.body.code === 'web.admin_only';
const textOf = (failure: unknown, fallback: string) => failure instanceof Error && failure.message ? failure.message : fallback;
const accountPath = '/api/account/buyer';

// The spend cap as one line: "€400 per dag · €1000 per week".
function useCapText() {
  const t = useT().buyRules;
  const format = useFormat();
  return (a: BuyerAccount) => [a.spend_cap_day_cents !== null && t.perDay(format.euro(a.spend_cap_day_cents)), a.spend_cap_week_cents !== null && t.perWeek(format.euro(a.spend_cap_week_cents))].filter(Boolean).join(' · ');
}

// A row: the label on the left, the control on the right, its help and
// error under it.
function Row({ id, label, help, error, children, sub }: { id: string; label: string; help?: string; error?: string; children: ReactNode; sub?: boolean }) {
  return <div className={'buy-row' + (sub ? ' is-sub' : '')}>
    <div className="buy-row-main"><div className="buy-row-label"><label htmlFor={id}>{label}</label>{help && <small id={`${id}-help`}>{help}</small>}</div>{children}</div>
    {error && <p className="field-error" id={`${id}-error`}>{error}</p>}
  </div>;
}
const described = (id: string, help: boolean, error: boolean) => [help && `${id}-help`, error && `${id}-error`].filter(Boolean).join(' ') || undefined;

export function BuyRulesPanel({ api, watchID, postcode, online, setDirty, roleLost }: {
  api: API; watchID: string; postcode: string; online: boolean;
  setDirty: (dirty: boolean) => void; roleLost: () => void;
}) {
  const lang = useLang();
  const t = useT().buyRules;
  const { common } = useT();
  const capText = useCapText();
  const [view, setView] = useState<BuyRulesView | null>(null);
  const [account, setAccount] = useState<BuyerAccountView | null>(null);
  const [draft, setDraft] = useState<RulesDraft | null>(null);
  const [dirty, setOwnDirty] = useState(false);
  const [loadError, setLoadError] = useState('');
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState<Problem | null>(null);
  const [note, setNote] = useState('');
  // A save came in between: the draft stays, Opnieuw laden takes the saved rules.
  const [conflict, setConflict] = useState(false);
  // The product is gone (archived elsewhere): nothing can be saved.
  const [gone, setGone] = useState(false);
  const [capOpen, setCapOpen] = useState(false);
  const form = useRef<HTMLFormElement>(null);
  const capButton = useRef<HTMLButtonElement>(null);
  const path = `/api/watches/${encodeURIComponent(watchID)}/buy-rules`;
  const mark = (value: boolean) => { setOwnDirty(value); setDirty(value); };
  // Gone another way (another product, a page, the tab hidden for a demoted admin), nothing is unsaved here.
  useEffect(() => () => setDirty(false), [setDirty]);
  // An answer that comes after the panel went changes nothing: not even the unsaved flag of the next one.
  const alive = useRef(true);
  useEffect(() => { alive.current = true; return () => { alive.current = false; }; }, []);
  // The language is read when the answer comes, so switching it doesn't load (and lose the draft) again.
  const words = useRef({ lang, failed: t.failed });
  words.current = { lang, failed: t.failed };
  // web.admin_only: the session looks again, and the server's words show in case the role stays.
  const adminLost = useCallback((failure: unknown) => { if (adminOnly(failure)) roleLost(); }, [roleLost]);
  // Loads the rules and the account; on a failure, its text.
  const load = useCallback(async (): Promise<true | string> => {
    setLoadError('');
    try {
      const [rules, buyer] = await Promise.all([api<BuyRulesView>(path), api<BuyerAccountView>(accountPath)]);
      if (!alive.current) return true;
      setView(rules); setAccount(buyer); setDraft(rulesDraft(rules.rules, words.current.lang)); setOwnDirty(false); setDirty(false); setConflict(false); setProblem(null);
      return true;
    } catch (failure) {
      const text = textOf(failure, words.current.failed);
      if (alive.current) { adminLost(failure); setLoadError(text); }
      return text;
    }
  }, [api, path, adminLost, setDirty]);
  useEffect(() => { void load(); }, [load]);
  // An error's field gets focus, once the form is enabled again.
  useEffect(() => { if (problem?.field && !busy) document.getElementById(problem.field)?.focus(); }, [problem, busy]);
  if (!draft || !view) return <div className="buy-rules">
    {loadError ? <><p role="alert" className="field-error">{loadError}</p><button type="button" className="secondary" onClick={() => void load()}>{t.retry}</button></>
      : <p role="status" className="field-note">{t.loading}</p>}
  </div>;
  const r = draft.rules;
  const capSet = hasCap(account?.settings);
  const change = (update: (d: RulesDraft) => void) => {
    setDraft(current => { if (!current) return current; const next = structuredClone(current); update(next); return next; });
    mark(true); setProblem(null); setNote('');
  };
  // Picked Automatisch, what it still needs shows at once.
  const missing: Problem | null = r.mode !== 'auto' ? null : !draft.max.trim() ? { field: 'buy-max', text: t.errors.autoNeedsMax }
    : !r.pickup.allowed && !r.shipping.allowed ? { field: 'buy-pickup', text: t.errors.autoNeedsDelivery } : null;
  const shown = problem ?? missing;
  const errorOf = (id: string) => shown?.field === id ? shown.text : undefined;
  const input = (id: string, value: string, set: (d: RulesDraft, value: string) => void, extra: { help?: string; placeholder?: string; decimal?: boolean; maxLength?: number } = {}) =>
    <input id={id} type="text" inputMode={extra.decimal === false ? 'numeric' : 'decimal'} autoComplete="off" value={value} placeholder={extra.placeholder} maxLength={extra.maxLength ?? 12}
      aria-invalid={errorOf(id) ? true : undefined} aria-describedby={described(id, !!extra.help, !!errorOf(id))} onChange={event => { const text = event.target.value; change(d => set(d, text)); }} />;
  const toggle = (id: string, checked: boolean, set: (d: RulesDraft, on: boolean) => void, disabled = false, help?: string) =>
    <input id={id} type="checkbox" role="switch" checked={checked} disabled={disabled} aria-invalid={errorOf(id) ? true : undefined} aria-describedby={described(id, !!help, !!errorOf(id))}
      onChange={event => { const on = event.target.checked; change(d => set(d, on)); }} />;
  const payBlocked = r.mode !== 'auto' ? t.payOnlyAuto : !r.shipping.allowed ? t.payNeedsShipping : !capSet ? t.payNeedsCap : '';
  async function save() {
    if (busy || !online || gone || !draft || !view) return;
    let rules;
    try { rules = rulesFrom(draft.rules.mode === 'off' ? restingDraft(draft, rulesDraft(view.rules, lang), capSet, lang) : draft, capSet, lang); }
    catch (failure) { if (failure instanceof BuyFieldError) { setProblem({ field: failure.field, text: failure.message }); return; } throw failure; }
    setBusy(true); setProblem(null); setNote('');
    try {
      const saved = await api<BuyRulesView>(path, 'PUT', { rules, revision: view.revision });
      if (!alive.current) return;
      setView(saved); setDraft(rulesDraft(saved.rules, lang)); mark(false); setConflict(false); setNote(t.saved);
    } catch (failure) {
      if (!alive.current) return;
      adminLost(failure);
      const text = textOf(failure, common.somethingWrong);
      const code = failure instanceof APIError ? failure.body.code : undefined;
      if (failure instanceof APIError && failure.status === 409) setConflict(true);
      if (failure instanceof APIError && failure.status === 404) setGone(true);
      // The cap went away elsewhere: show the account as it is now.
      if (code === 'buy.pay_needs_cap') api<BuyerAccountView>(accountPath).then(setAccount, () => {});
      setProblem({ field: fieldOf(code, 'rules'), text });
    } finally { if (alive.current) setBusy(false); }
  }
  async function reload() {
    setBusy(true); setNote(''); setProblem(null);
    const result = await load();
    if (!alive.current) return;
    // The form stays up: a failure shows by the save bar, not where the first load's would.
    if (result === true) setNote(t.loaded); else setProblem({ text: result });
    setBusy(false);
  }
  const quiet = r.mode === 'off';
  return <div className="buy-rules">
    <div className="section-heading"><h3>{t.title}</h3><p>{t.later}</p></div>
    <form id="buy-rules-form" ref={form} className="buy-form" noValidate onSubmit={event => { event.preventDefault(); void save(); }}>
      <fieldset className="buy-fields" disabled={busy || gone}>
        <fieldset className="buy-modes" aria-describedby={errorOf('buy-mode') ? 'buy-mode-error' : undefined}>
          <legend className="visually-hidden">{t.mode}</legend>
          {(['off', 'ask', 'auto'] as BuyMode[]).map(mode => <label key={mode} className={'buy-mode' + (r.mode === mode ? ' is-on' : '')}>
            <input type="radio" name="buy-mode" id={mode === 'off' ? 'buy-mode' : `buy-mode-${mode}`} value={mode} checked={r.mode === mode} onChange={() => change(d => {
              d.rules.mode = mode;
              // Paying without a yes is only for Automatisch.
              if (mode !== 'auto') d.rules.pay_without_yes = false;
            })} />
            <span><b>{t.modes[mode][0]}</b><small>{t.modes[mode][1]}</small></span>
          </label>)}
          {errorOf('buy-mode') && <p className="field-error" id="buy-mode-error">{errorOf('buy-mode')}</p>}
        </fieldset>
        <fieldset className={'buy-groups' + (quiet ? ' is-quiet' : '')} disabled={quiet}>
          <section className="buy-group" aria-labelledby="buy-price-title"><h4 id="buy-price-title">{t.groups.price}</h4>
            <Row id="buy-opening" label={t.opening} help={r.price.opening === 'percent' ? undefined : t.openingHelp} error={errorOf('buy-opening')}>
              <select id="buy-opening" value={r.price.opening} aria-describedby={described('buy-opening', r.price.opening !== 'percent', !!errorOf('buy-opening'))} onChange={event => { const value = event.target.value as Opening; change(d => { d.rules.price.opening = value; }); }}>
                {openings.map(value => <option key={value} value={value}>{t.openings[value]}</option>)}
              </select>
            </Row>
            {r.price.opening === 'percent' && <Row id="buy-opening-percent" label={t.openingPercent} sub error={errorOf('buy-opening-percent')}>
              {input('buy-opening-percent', draft.openingPercent, (d, v) => { d.openingPercent = v; }, { decimal: false, maxLength: 3 })}</Row>}
            <Row id="buy-max" label={t.max} help={t.maxHelp} error={errorOf('buy-max')}>{input('buy-max', draft.max, (d, v) => { d.max = v; }, { help: t.maxHelp })}</Row>
            <Row id="buy-step" label={t.step} error={errorOf('buy-step')}>{input('buy-step', draft.step, (d, v) => { d.step = v; })}</Row>
            <Row id="buy-bid-listings" label={t.bidListings}>{toggle('buy-bid-listings', r.bid_listings.allowed, (d, on) => { d.rules.bid_listings.allowed = on; })}</Row>
            {r.bid_listings.allowed && <Row id="buy-bid-max" label={t.bidMax} help={t.sameAsMax} sub error={errorOf('buy-bid-max')}>{input('buy-bid-max', draft.bidMax, (d, v) => { d.bidMax = v; }, { help: t.sameAsMax, placeholder: draft.max })}</Row>}
          </section>
          <section className="buy-group" aria-labelledby="buy-delivery-title"><h4 id="buy-delivery-title">{t.groups.delivery}</h4>
            <Row id="buy-pickup" label={t.pickup} help={r.pickup.allowed && !postcode.trim() ? t.noPostcode : undefined} error={errorOf('buy-pickup')}>
              {toggle('buy-pickup', r.pickup.allowed, (d, on) => { d.rules.pickup.allowed = on; }, false, r.pickup.allowed && !postcode.trim() ? t.noPostcode : undefined)}</Row>
            {r.pickup.allowed && <Row id="buy-pickup-km" label={t.km} sub error={errorOf('buy-pickup-km')}>{input('buy-pickup-km', draft.km, (d, v) => { d.km = v; }, { decimal: false, maxLength: 3 })}</Row>}
            <Row id="buy-shipping" label={t.shipping}>{toggle('buy-shipping', r.shipping.allowed, (d, on) => {
              d.rules.shipping.allowed = on;
              // Paying without a yes needs shipping: off, it goes off too.
              if (!on) d.rules.pay_without_yes = false;
            })}</Row>
            {r.shipping.allowed && <>
              <Row id="buy-shipping-cost" label={t.shippingCost} sub error={errorOf('buy-shipping-cost')}>{input('buy-shipping-cost', draft.shippingCost, (d, v) => { d.shippingCost = v; })}</Row>
              <Row id="buy-protection" label={t.protection} sub>{toggle('buy-protection', r.shipping.only_with_buyer_protection, (d, on) => { d.rules.shipping.only_with_buyer_protection = on; })}</Row>
            </>}
          </section>
          <section className="buy-group" aria-labelledby="buy-pay-title"><h4 id="buy-pay-title">{t.groups.pay}</h4>
            <Row id="buy-pay" label={t.pay} help={payBlocked || undefined} error={errorOf('buy-pay')}>
              {toggle('buy-pay', r.pay_without_yes, (d, on) => { d.rules.pay_without_yes = on; }, !!payBlocked && !r.pay_without_yes, payBlocked || undefined)}</Row>
            {r.mode === 'auto' && r.shipping.allowed && (capSet && account
              ? <div className="buy-cap"><span>{t.cap(capText(account.settings))}</span><button ref={capButton} type="button" className="link-button" aria-label={t.changeCap} onClick={() => setCapOpen(true)}>{t.change}</button></div>
              : <p className="buy-cap-link"><button ref={capButton} type="button" className="link-button" onClick={() => setCapOpen(true)}>{t.setCap}</button></p>)}
          </section>
          <section className="buy-group" aria-labelledby="buy-safety-title"><h4 id="buy-safety-title">{t.groups.safety}</h4>
            <Row id="buy-scam" label={t.scam}>
              <select id="buy-scam" value={r.scam.stop_from} onChange={event => { const value = event.target.value as ScamStop; change(d => {
                d.rules.scam.stop_from = value;
                // A percentage starts somewhere; away from it, the server clears it.
                if (value === 'percent' && !d.scamPercent.trim()) d.scamPercent = '50';
              }); }}>{scamStops.map(value => <option key={value} value={value}>{t.scamStops[value]}</option>)}</select>
            </Row>
            {r.scam.stop_from === 'percent' && <Row id="buy-scam-percent" label={t.scamPercent} sub error={errorOf('buy-scam-percent')}>{input('buy-scam-percent', draft.scamPercent, (d, v) => { d.scamPercent = v; }, { decimal: false, maxLength: 3 })}</Row>}
            <Row id="buy-max-open" label={t.maxOpen} error={errorOf('buy-max-open')}>{input('buy-max-open', draft.maxOpen, (d, v) => { d.maxOpen = v; }, { decimal: false, maxLength: 2 })}</Row>
            <Row id="buy-stop-others" label={t.stopOthers}>{toggle('buy-stop-others', r.negotiations.stop_others_on_deal, (d, on) => { d.rules.negotiations.stop_others_on_deal = on; })}</Row>
          </section>
          <section className="buy-group is-wide" aria-labelledby="buy-tone-title"><h4 id="buy-tone-title">{t.groups.tone}</h4>
            <div className="field"><label htmlFor="buy-tone">{t.tone}</label>
              <input id="buy-tone" type="text" autoComplete="off" value={r.tone} placeholder={t.tonePlaceholder} maxLength={limits.tone + 20} aria-invalid={errorOf('buy-tone') ? true : undefined} aria-describedby={errorOf('buy-tone') ? 'buy-tone-error' : undefined}
                onChange={event => { const value = event.target.value; change(d => { d.rules.tone = value; }); }} />
              {errorOf('buy-tone') && <p className="field-error" id="buy-tone-error">{errorOf('buy-tone')}</p>}</div>
          </section>
        </fieldset>
      </fieldset>
      {problem && !problem.field && <p role="alert" className="field-error">{problem.text}</p>}
      <div className="save-bar buy-save-bar">
        <span id="buy-save-state" role="status">{busy ? t.saveBar.saving : note || (dirty ? t.saveBar.dirty : t.saveBar.saved)}</span>
        <div className="button-group">
          <button type="button" id="buy-reload" className="secondary" disabled={busy || !online || gone || (!dirty && !conflict)} onClick={() => void reload()}>{t.saveBar.reload}</button>
          <button type="submit" id="buy-save" className="primary" disabled={busy || !online || gone || !dirty}>{busy ? t.saveBar.wait : t.saveBar.save}</button>
        </div>
      </div>
    </form>
    {capOpen && account && <CapSheet api={api} account={account} online={online} roleLost={roleLost} close={saved => {
      setCapOpen(false);
      if (saved) { setAccount(saved); setProblem(current => current?.field === 'buy-pay' ? null : current); }
      // The button may have turned into the other one: focus goes to whichever is there.
      requestAnimationFrame(() => (capButton.current ?? document.getElementById('buy-pay'))?.focus());
    }} />}
  </div>;
}

// The spend cap, set in place (#76, X): a sheet over the rules, so their
// unsaved changes stay. It saves the account's rules as they are, with the
// new caps.
// The sheet's fields for the card's: buyer-cap-day is cap-sheet-day.
const sheetField = (field: string | undefined) => field === 'buyer-cap-day' ? 'cap-sheet-day' : field === 'buyer-cap-week' ? 'cap-sheet-week' : undefined;
function CapSheet({ api, account, online, roleLost, close }: { api: API; account: BuyerAccountView; online: boolean; roleLost: () => void; close: (saved?: BuyerAccountView) => void }) {
  const lang = useLang();
  const t = useT().buyRules;
  const { common } = useT();
  const dialog = useRef<HTMLDialogElement>(null);
  const [current, setCurrent] = useState(account);
  const [day, setDay] = useState(() => centsToEuro(account.settings.spend_cap_day_cents, lang));
  const [week, setWeek] = useState(() => centsToEuro(account.settings.spend_cap_week_cents, lang));
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState<Problem | null>(null);
  useEffect(() => { dialog.current?.showModal(); }, []);
  useEffect(() => { if (problem?.field && !busy) document.getElementById(problem.field)?.focus(); }, [problem, busy]);
  const hide = (saved?: BuyerAccountView) => { if (busy && !saved) return; dialog.current?.close(); close(saved); };
  async function save() {
    if (busy || !online) return;
    let caps;
    try { caps = capsFrom(day, week, lang); }
    catch (failure) { if (failure instanceof BuyFieldError) { setProblem({ field: sheetField(failure.field), text: failure.message }); return; } throw failure; }
    setBusy(true); setProblem(null);
    try {
      const saved = await api<BuyerAccountView>(accountPath, 'PUT', { settings: { ...current.settings, ...caps }, revision: current.revision });
      setBusy(false); hide(saved);
    } catch (failure) {
      if (adminOnly(failure)) roleLost();
      // Saved elsewhere meanwhile: what was typed stays, a field left alone takes what's saved now. Busy until then.
      if (failure instanceof APIError && failure.status === 409) {
        try {
          const fresh = await api<BuyerAccountView>(accountPath);
          const rebased = rebaseAccount({ ...accountDraft(current.settings, lang), day, week }, current.settings, fresh.settings, lang);
          setCurrent(fresh); setDay(rebased.day); setWeek(rebased.week);
        } catch { /* the message says to look again */ }
      }
      setBusy(false);
      const code = failure instanceof APIError ? failure.body.code : undefined;
      setProblem({ field: sheetField(fieldOf(code, 'account')), text: textOf(failure, common.somethingWrong) });
    }
  }
  const fieldProps = (id: string, value: string, set: (value: string) => void) => ({
    id, value, type: 'text', inputMode: 'decimal' as const, autoComplete: 'off', maxLength: 12,
    'aria-invalid': problem?.field === id || undefined, 'aria-describedby': problem?.field === id ? 'cap-sheet-error' : undefined,
    onChange: (event: { target: { value: string } }) => { set(event.target.value); setProblem(null); },
  });
  return <dialog ref={dialog} className="add-sheet cap-sheet" aria-labelledby="cap-sheet-title" aria-describedby="cap-sheet-text" onCancel={event => { event.preventDefault(); hide(); }}
    onClick={event => { if (event.target === event.currentTarget) hide(); }}>
    <form className="add-sheet-body" noValidate onSubmit={event => { event.preventDefault(); void save(); }}>
      <h2 id="cap-sheet-title">{t.capSheet.title}</h2>
      <p id="cap-sheet-text" className="field-note">{t.capSheet.text}</p>
      <fieldset className="buy-cap-fields" disabled={busy}>
        <div className="field"><label htmlFor="cap-sheet-day">{t.capSheet.day}</label><input {...fieldProps('cap-sheet-day', day, setDay)} /></div>
        <div className="field"><label htmlFor="cap-sheet-week">{t.capSheet.week}</label><input {...fieldProps('cap-sheet-week', week, setWeek)} /></div>
      </fieldset>
      {problem && <p id="cap-sheet-error" role="alert" className="field-error">{problem.text}</p>}
      <div className="rules-panel-actions">
        <button type="button" className="secondary" disabled={busy} onClick={() => hide()}>{t.capSheet.cancel}</button>
        <button type="submit" className="primary" disabled={busy || !online}>{busy ? t.capSheet.saving : t.capSheet.save}</button>
      </div>
    </form>
  </dialog>;
}

// The account's Koopregels on Profiel (#76, 1): a card like E-mailadres,
// whose Wijzigen opens the form inside it. A half-filled form is unsaved.
export function BuyerCard({ api, setDirty, roleLost }: { api: API; setDirty: (dirty: boolean) => void; roleLost: () => void }) {
  const lang = useLang();
  const t = useT().buyRules;
  const { common, account: accountText } = useT();
  const capText = useCapText();
  const [view, setView] = useState<BuyerAccountView | null>(null);
  const [loadError, setLoadError] = useState('');
  const [draft, setDraft] = useState<AccountDraft | null>(null);
  const [dirty, setOwnDirty] = useState(false);
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState<Problem | null>(null);
  const [note, setNote] = useState('');
  const [focusChange, setFocusChange] = useState(false);
  // The control that takes the focus once it's on the page: a new time's day, or Tijd toevoegen after a removal.
  const [focusID, setFocusID] = useState<string | null>(null);
  const changeButton = useRef<HTMLButtonElement>(null);
  const mark = (value: boolean) => { setOwnDirty(value); setDirty(value); };
  useEffect(() => () => setDirty(false), [setDirty]);
  // Read when the answer comes, so switching the language doesn't load again under an open form.
  const failedText = useRef(t.failed);
  failedText.current = t.failed;
  const alive = useRef(true);
  useEffect(() => { alive.current = true; return () => { alive.current = false; }; }, []);
  const load = useCallback(() => {
    setLoadError('');
    api<BuyerAccountView>(accountPath).then(answer => { if (alive.current) setView(answer); }, failure => {
      if (!alive.current) return;
      if (adminOnly(failure)) roleLost();
      setLoadError(textOf(failure, failedText.current));
    });
  }, [api, roleLost]);
  useEffect(load, [load]);
  useEffect(() => { if (problem?.field && !busy) document.getElementById(problem.field)?.focus(); }, [problem, busy]);
  useEffect(() => { if (focusChange) { changeButton.current?.focus(); setFocusChange(false); } }, [focusChange]);
  useEffect(() => { if (focusID) { document.getElementById(focusID)?.focus(); setFocusID(null); } }, [focusID]);
  const edit = (update: (d: AccountDraft) => void) => {
    setDraft(current => { if (!current) return current; const next = structuredClone(current); update(next); return next; });
    mark(true); setProblem(null); setNote('');
  };
  const close = () => { setDraft(null); mark(false); setProblem(null); setFocusChange(true); };
  async function save() {
    if (busy || !draft || !view) return;
    let settings;
    try { settings = accountFrom(view.settings, draft, lang); }
    catch (failure) { if (failure instanceof BuyFieldError) { setProblem({ field: failure.field, text: failure.message }); return; } throw failure; }
    setBusy(true); setProblem(null);
    try {
      const saved = await api<BuyerAccountView>(accountPath, 'PUT', { settings, revision: view.revision });
      setView(saved); setBusy(false); close(); setNote(t.account.saved);
    } catch (failure) {
      if (adminOnly(failure)) roleLost();
      // Saved elsewhere meanwhile: what was typed stays, a field left alone takes what's saved now. Busy until then.
      if (failure instanceof APIError && failure.status === 409) {
        try {
          const fresh = await api<BuyerAccountView>(accountPath);
          setView(fresh); setDraft(current => current && rebaseAccount(current, view.settings, fresh.settings, lang));
        } catch { /* the message says to look again */ }
      }
      setBusy(false);
      const code = failure instanceof APIError ? failure.body.code : undefined;
      setProblem({ field: fieldOf(code, 'account'), text: textOf(failure, common.somethingWrong) });
    }
  }
  const s = view?.settings;
  const summary = !s ? '' : [s.first_name, s.pickup_times.length > 0 && t.account.times(s.pickup_times.length), hasCap(s) && capText(s)].filter(Boolean).join(' · ') || t.account.empty;
  const errorFor = (id: string) => problem?.field === id ? problem.text : undefined;
  const timeLabel = (day: Day, from: string, to: string) => `${t.days[day]} ${from}–${to}`;
  return <section className="account-card" aria-labelledby="account-buyer-title" aria-busy={busy}>
    <div className="account-card-head">
      <div><h3 id="account-buyer-title">{t.account.title}</h3>{!draft && <p>{view ? summary : loadError ? '' : t.loading}</p>}
        {!draft && hasOwn(s) && <p className="buyer-guarded"><span aria-hidden="true">✓</span> {s?.phone ? (s.street || s.postcode ? t.account.guarded : t.account.guardedPhone) : t.account.guardedAddress}</p>}</div>
      {!draft && view && <button ref={changeButton} type="button" className="secondary" disabled={busy} onClick={() => { setNote(''); setProblem(null); setDraft(accountDraft(view.settings, lang)); }}>{accountText.change}</button>}
    </div>
    {loadError && <><p role="alert" className="field-error">{loadError}</p>{!view && <button type="button" className="secondary" onClick={load}>{t.retry}</button>}</>}
    {draft && <form className="account-form buyer-form" noValidate onSubmit={event => { event.preventDefault(); void save(); }}>
      <fieldset disabled={busy}>
        <div className="field"><label htmlFor="buyer-first-name">{t.account.firstName}</label>
          <input id="buyer-first-name" type="text" autoComplete="given-name" autoFocus value={draft.firstName} maxLength={limits.firstName + 10} onChange={event => { const v = event.target.value; edit(d => { d.firstName = v; }); }}
            aria-invalid={errorFor('buyer-first-name') ? true : undefined} aria-describedby={['buyer-first-name-help', errorFor('buyer-first-name') && 'buyer-error'].filter(Boolean).join(' ')} />
          <small id="buyer-first-name-help">{t.account.firstNameHelp}</small></div>
        <fieldset className="buyer-times" id="buyer-pickup-times" tabIndex={-1} aria-describedby={errorFor('buyer-pickup-times') ? 'buyer-error' : undefined}>
          <legend>{t.account.pickupTimes}</legend>
          {draft.times.length === 0 && <p className="field-note">{t.account.noTimes}</p>}
          {draft.times.map((time, index) => <div className="buyer-time" key={index} role="group" aria-label={timeLabel(time.day, time.from, time.to)}>
            <label className="visually-hidden" htmlFor={`buyer-time-${index}-day`}>{t.account.day}</label>
            <select id={`buyer-time-${index}-day`} value={time.day} onChange={event => { const v = event.target.value as Day; edit(d => { d.times[index].day = v; }); }}>
              {days.map(day => <option key={day} value={day}>{t.days[day]}</option>)}
            </select>
            <label className="visually-hidden" htmlFor={`buyer-time-${index}-from`}>{t.account.from}</label>
            <input id={`buyer-time-${index}-from`} type="time" value={time.from} aria-invalid={errorFor(`buyer-time-${index}-from`) ? true : undefined} aria-describedby={errorFor(`buyer-time-${index}-from`) ? 'buyer-error' : undefined} onChange={event => { const v = event.target.value; edit(d => { d.times[index].from = v; }); }} />
            <span aria-hidden="true">–</span>
            <label className="visually-hidden" htmlFor={`buyer-time-${index}-to`}>{t.account.to}</label>
            <input id={`buyer-time-${index}-to`} type="time" value={time.to} aria-invalid={errorFor(`buyer-time-${index}-to`) ? true : undefined} aria-describedby={errorFor(`buyer-time-${index}-to`) ? 'buyer-error' : undefined}
              onChange={event => { const v = event.target.value; edit(d => { d.times[index].to = v; }); }} />
            <button type="button" className="rule-remove" aria-label={t.account.removeTime(timeLabel(time.day, time.from, time.to))} onClick={() => {
              edit(d => { d.times.splice(index, 1); });
              setFocusID('buyer-add-time');
            }}><span aria-hidden="true">×</span></button>
          </div>)}
          <button id="buyer-add-time" type="button" className="link-button buyer-add" disabled={draft.times.length >= limits.pickupTimes} onClick={() => {
            const index = draft.times.length;
            edit(d => { d.times.push({ day: 'sat', from: '10:00', to: '16:00' }); });
            setFocusID(`buyer-time-${index}-day`);
          }}>{t.account.addTime}</button>
        </fieldset>
        <div className="grid">
          <div className="field"><label htmlFor="buyer-cap-day">{t.account.capDay}</label>
            <input id="buyer-cap-day" type="text" inputMode="decimal" autoComplete="off" maxLength={12} value={draft.day} onChange={event => { const v = event.target.value; edit(d => { d.day = v; }); }}
              aria-invalid={errorFor('buyer-cap-day') ? true : undefined} aria-describedby={errorFor('buyer-cap-day') ? 'buyer-error' : undefined} /></div>
          <div className="field"><label htmlFor="buyer-cap-week">{t.account.capWeek}</label>
            <input id="buyer-cap-week" type="text" inputMode="decimal" autoComplete="off" maxLength={12} value={draft.week} onChange={event => { const v = event.target.value; edit(d => { d.week = v; }); }}
              aria-invalid={errorFor('buyer-cap-week') ? true : undefined} aria-describedby={errorFor('buyer-cap-week') ? 'buyer-error' : undefined} /></div>
        </div>
        <fieldset className="buyer-own" aria-describedby="buyer-own-help">
          <legend>{t.account.ownTitle}</legend>
          <p id="buyer-own-help" className="field-note">{t.account.ownHelp}</p>
          <div className="grid"><div className="field"><label htmlFor="buyer-phone">{t.account.phone}</label>
            <input id="buyer-phone" type="tel" autoComplete="tel" maxLength={30} value={draft.phone} onChange={event => { const v = event.target.value; edit(d => { d.phone = v; }); }}
              aria-invalid={errorFor('buyer-phone') ? true : undefined} aria-describedby={errorFor('buyer-phone') ? 'buyer-error' : undefined} /></div></div>
          <div className="grid buyer-address">
            <div className="field"><label htmlFor="buyer-street">{t.account.street}</label>
              <input id="buyer-street" type="text" autoComplete="address-line1" maxLength={limits.street + 10} value={draft.street} onChange={event => { const v = event.target.value; edit(d => { d.street = v; }); }}
                aria-invalid={errorFor('buyer-street') ? true : undefined} aria-describedby={errorFor('buyer-street') ? 'buyer-error' : undefined} /></div>
            <div className="field"><label htmlFor="buyer-postcode">{t.account.postcode}</label>
              <input id="buyer-postcode" type="text" autoComplete="postal-code" autoCapitalize="characters" maxLength={10} value={draft.postcode} onChange={event => { const v = event.target.value; edit(d => { d.postcode = v; }); }}
                aria-invalid={errorFor('buyer-postcode') ? true : undefined} aria-describedby={errorFor('buyer-postcode') ? 'buyer-error' : undefined} /></div>
          </div>
        </fieldset>
        {problem && <p id="buyer-error" role="alert" className="field-error">{problem.text}</p>}
        <div className="button-group"><button type="submit" className="primary" disabled={!dirty}>{busy ? t.account.saving : t.account.save}</button><button type="button" className="quiet-button" onClick={close}>{t.account.cancel}</button></div>
      </fieldset>
    </form>}
    <div role="status">{note && <p className="ob-note is-ok account-note">{note}</p>}</div>
  </section>;
}
