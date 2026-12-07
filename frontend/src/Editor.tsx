import { useEffect, useRef, useState, type ReactNode } from 'react';
import type { API, Config, RuntimeView, SettingsView } from './types';
import { categoryFor, fieldsFor, FieldError, fromDraft, toDraft, type Draft, type FieldSpec, type Tab } from './fields';
import { Badge } from './Dashboard';
import { useLang, useT } from './i18n';
import { BuyRulesPanel } from './BuyRules';
import { useFormat } from './i18n/format';

function Field({ field, value, error, change }: { field: FieldSpec; value: string | boolean; error?: string; change: (id: string, value: string | boolean) => void }) {
  const description = [field.help && `${field.id}-help`, error && `${field.id}-error`].filter(Boolean).join(' ') || undefined;
  const common = { id: field.id, 'aria-describedby': description, 'aria-invalid': error ? true : undefined, 'data-path': field.path };
  if (field.type === 'checkbox') return <div>
    <label className={'check' + (field.id === 'notifications-enabled' ? ' prominent' : '')}><input {...common} type="checkbox" checked={Boolean(value)} onChange={event => change(field.id, event.target.checked)} /><span>{field.label}{field.help && <small id={`${field.id}-help`}>{field.help}</small>}</span></label>
    {error && <p className="field-error" id={`${field.id}-error`}>{error}</p>}
  </div>;
  return <div className="field">
    <label htmlFor={field.id}>{field.label}</label>
    {field.options ? <select {...common} value={String(value)} onChange={event => change(field.id, event.target.value)}>{field.options.map(([v, label]) => <option key={v} value={v}>{label}</option>)}</select>
      : field.rows ? <textarea {...common} rows={field.rows} value={String(value)} onChange={event => change(field.id, event.target.value)} placeholder={field.placeholder} className={field.kind === 'json' ? 'code' : undefined} spellCheck={field.kind === 'json' ? false : undefined} />
        : <input {...common} value={String(value)} onChange={event => change(field.id, event.target.value)} type={field.type ?? 'text'} inputMode={field.type === 'number' ? field.step === 1 ? 'numeric' : 'decimal' : undefined} min={field.min} max={field.max} step={field.step} required={field.required} maxLength={field.maxLength} pattern={field.pattern} placeholder={field.placeholder} autoComplete={field.id === 'postcode' ? 'postal-code' : 'off'} />}
    {field.help && <small id={`${field.id}-help`}>{field.help}</small>}
    {error && <p className="field-error" id={`${field.id}-error`}>{error}</p>}
  </div>;
}
// The editor's tabs: the product's settings, and for admins its Koopregels
// (#76), which have their own form, save bar and unsaved flag.
type EditorTab = Tab | 'buy';
export function Editor({ view, isNew, runtime, missing, working, online, telegramReady, dirty, setDirty, setBuyDirty, roleLost, save, reload, monitor, check, resume, notify, link, api, admin, initialTab = 'search' }: {
  api: API; admin: boolean; initialTab?: Tab;
  // The Koopregels tab's unsaved flag, and what to do when the server says the account is no admin any more.
  setBuyDirty: (dirty: boolean) => void; roleLost: () => void;
  view: SettingsView; isNew: boolean; runtime: RuntimeView | null; missing: boolean;
  working: boolean; online: boolean; telegramReady: boolean; dirty: boolean; setDirty: (dirty: boolean) => void;
  save: (config: Config) => void; reload: () => void; monitor: () => void; check: () => void; resume: () => void;
  notify: (message: string) => void; link: ReactNode;
}) {
  const lang = useLang();
  const { editor: t, buyRules: buyText } = useT();
  const format = useFormat();
  const fields = fieldsFor(lang);
  const [draft, setDraft] = useState<Draft>(() => toDraft(view.config));
  const [category, setCategory] = useState(() => categoryFor(view.config));
  const [tab, setTab] = useState<EditorTab>(initialTab);
  // The Koopregels load when their tab first opens, and then stay, so switching tabs keeps their draft.
  const [buySeen, setBuySeen] = useState(false);
  const buy = admin && !isNew;
  useEffect(() => { if (tab === 'buy') setBuySeen(true); }, [tab]);
  // No longer an admin: the tab goes, and the view moves to Zoeken.
  useEffect(() => {
    if (buy || tab !== 'buy') return;
    setTab('search'); setBuySeen(false);
    requestAnimationFrame(() => { if (!document.activeElement || document.activeElement === document.body) document.getElementById('tab-search')?.focus(); });
  }, [buy, tab]);
  const [error, setError] = useState<FieldError | null>(null);
  const [advanced, setAdvanced] = useState(false);
  const [focusField, setFocusField] = useState<string | null>(null);
  const form = useRef<HTMLFormElement>(null);
  const tabs = useRef<HTMLDivElement>(null);
  // Only explicit load/save responses replace the draft, never polling snapshots.
  useEffect(() => { setDraft(toDraft(view.config)); setCategory(categoryFor(view.config)); setError(null); }, [view]);
  useEffect(() => {
    if (focusField) { form.current?.querySelector<HTMLElement>(`#${focusField}`)?.focus(); setFocusField(null); }
  }, [focusField, tab, advanced, category]);
  const change = (id: string, value: string | boolean) => { setDraft(previous => ({ ...previous, [id]: value })); setDirty(true); setError(null); notify(''); };
  const maxEuro = Number(String(draft['notify-max']).trim().replace(',', '.'));
  const alertsHelp = !telegramReady ? t.notifications.linkFirst : maxEuro > 0 ? t.notifications.atMax(format.euro(Math.round(maxEuro * 100))) : t.notifications.byRules;
  const field = (id: string) => {
    let spec = fields.find(f => f.id === id)!;
    // The error says the same as the help when Telegram isn't linked.
    if (id === 'notifications-enabled') spec = { ...spec, help: error?.field === id ? undefined : alertsHelp };
    return <Field key={id} field={spec} value={draft[id]} change={change} error={error?.field === id ? error.message : undefined} />;
  };
  const group = (...ids: string[]) => <div className="grid">{ids.map(field)}</div>;
  const sellerFields = <div className="seller-settings"><h4>{t.sellers.title}</h4>{field('message-mode')}{field('message-template')}{field('message-age')}<p className="field-note">{t.sellers.note}</p><div className="message-preview"><strong>{t.sellers.preview}</strong><p>{String(draft['message-template'] || '').replace(/\{(title|price|city)\}/g, (_, key: string) => ({title: String(draft.query || t.sellers.sample.title), price: t.sellers.sample.price, city: t.sellers.sample.city}[key] ?? ''))}</p></div></div>;
  const stale = !isNew && (missing || !runtime || view.revision !== runtime.revision);
  const cooling = !!runtime && runtime.next_poll_ms > Date.now();
  const disabled = working || !online || dirty || stale || isNew;
  const state = isNew ? 'new' : runtime?.state ?? 'unavailable';
  const runtimeError = runtime?.blocked_reason || runtime?.last_action_error || runtime?.last_error;
  const tabIDs: EditorTab[] = buy ? ['search', 'monitor', 'notifications', 'buy'] : ['search', 'monitor', 'notifications'];
  function submit() {
    if (working || !online) return;
    try {
      // Preserve browser checks too: a partially typed number can have an empty
      // value while validity.badInput is true, and must not silently become null.
      const controls = Array.from(form.current?.elements ?? []) as HTMLInputElement[];
      const invalid = controls.find(control => control.willValidate && !control.validity.valid);
      if (invalid) throw new FieldError(invalid.id, invalid.validationMessage);
      save(fromDraft(view.config, draft, telegramReady, lang));
    }
    catch (failure) {
      if (!(failure instanceof FieldError)) throw failure;
      setError(failure); notify(failure.message);
      setTab(fields.find(f => f.id === failure.field)?.tab ?? 'notifications');
      setAdvanced(true);
      if (['parent-category', 'child-category'].includes(failure.field)) setCategory('custom');
      setFocusField(failure.field);
    }
  }
  return <div className="workspace" id="watch-editor">
    <section className="settings" aria-label={t.settings}>
      <div className="tabs" role="tablist" aria-label={t.sections} ref={tabs}>
        {tabIDs.map((id, index) => <button key={id} type="button" role="tab" id={`tab-${id}`} aria-controls={`panel-${id}`} aria-selected={tab === id} tabIndex={tab === id ? 0 : -1} onClick={() => setTab(id)} onKeyDown={event => {
          const next = event.key === 'ArrowRight' ? (index + 1) % tabIDs.length : event.key === 'ArrowLeft' ? (index + tabIDs.length - 1) % tabIDs.length : event.key === 'Home' ? 0 : event.key === 'End' ? tabIDs.length - 1 : -1;
          if (next < 0) return;
          event.preventDefault(); setTab(tabIDs[next]); tabs.current?.querySelectorAll<HTMLButtonElement>('button')[next].focus();
        }}>{id === 'buy' ? buyText.tab : t.tabs[id]}</button>)}
      </div>
      <form id="settings-form" ref={form} noValidate onSubmit={event => { event.preventDefault(); submit(); }}>
        <fieldset id="settings-fields" disabled={working}>
          <div role="tabpanel" id="panel-search" aria-labelledby="tab-search" hidden={tab !== 'search'}>
            <div className="section-heading"><h3>{t.search.title}</h3><p>{t.search.intro}</p></div>
            {field('query')}
            {field('notify-max')}
			{field('show-reserved')}
            {field('discovery')}
            <p className="field-note">{t.search.discoveryNote}</p>
            {group('postcode', 'distance')}
            <details className="advanced" open={advanced} onToggle={event => setAdvanced(event.currentTarget.open)}><summary>{t.search.advanced}</summary><p className="muted">{t.search.advancedNote}</p>
            <div className="field"><label htmlFor="category">{t.search.category}</label><select id="category" value={category} onChange={event => {
              const value = event.target.value; setCategory(value); setDirty(true); setError(null);
              if (value !== 'custom') setDraft(previous => ({ ...previous, 'parent-category': value === 'any' ? '' : '356', 'child-category': value === 'ps5' ? '2954' : value === 'games' ? '2952' : '' }));
            }}>{(['any', 'ps5', 'games', 'custom'] as const).map(value => <option key={value} value={value}>{t.search.categories[value]}</option>)}</select></div>
            <div id="custom-category" hidden={category !== 'custom'}>{group('parent-category', 'child-category')}</div>
            {group('search-min', 'search-max')}{group('sort-by', 'sort-order')}
              {group('limit', 'offset')}{['offered-since', 'attribute-ids', 'attribute-keys', 'attribute-ranges', 'extra-params'].map(field)}
            </details>
          </div>
          <div role="tabpanel" id="panel-monitor" aria-labelledby="tab-monitor" hidden={tab !== 'monitor'}>
            <div className="section-heading"><h3>{t.monitor.title}</h3><p>{t.monitor.intro}</p></div>
            <div className="notice"><strong>{t.monitor.noAllowance}</strong><p>{t.monitor.noAllowanceText}</p></div>
            {field('notify-existing')}
            <div className="explanation"><h4>{t.monitor.howTitle}</h4>{t.monitor.how.map(text => <p key={text}>{text}</p>)}</div>
          </div>
          <div role="tabpanel" id="panel-notifications" aria-labelledby="tab-notifications" hidden={tab !== 'notifications'}>
            <div className="section-heading"><h3>{t.notifications.phone}</h3></div>
            {link}
            {field('notifications-enabled')}
            <div className="section-heading rules-heading"><h3>{t.notifications.title}</h3><p>{t.notifications.intro}</p></div>
            <p className="field-note">{t.notifications.note}</p>
            {field('notify-min')}
            <fieldset className="price-types"><legend>{t.notifications.priceTypes}</legend>
              <label className="check"><input type="checkbox" id="fixed-price" checked={Boolean(draft['fixed-price'])} onChange={event => change('fixed-price', event.target.checked)} aria-invalid={error?.field === 'fixed-price' || undefined} aria-describedby={error?.field === 'fixed-price' ? 'price-types-error' : undefined} /><span>{t.notifications.fixed}</span></label>
              <label className="check"><input type="checkbox" id="bid-price" checked={Boolean(draft['bid-price'])} onChange={event => change('bid-price', event.target.checked)} aria-describedby="bid-help" /><span>{t.notifications.bids}<small id="bid-help">{t.notifications.bidsHelp}</small></span></label>
              {error?.field === 'fixed-price' && <p id="price-types-error" className="field-error">{error.message}</p>}
            </fieldset>
			{group('include', 'exclude')}{['skip-reserved', 'skip-promoted', 'notify-drops'].map(field)}{group('price-drop', 'alert-age')}
            <p className="field-note">{t.notifications.rulesNote}</p>
            {sellerFields}
          </div>
        </fieldset>
        <div className="save-bar" hidden={tab === 'buy'}><span id="save-state" role="status">{working ? t.saveBar.working : isNew ? t.saveBar.isNew : dirty ? t.saveBar.dirty : t.saveBar.saved}</span><div className="button-group"><button type="button" id="discard" className="secondary" disabled={working || isNew || !online || missing} onClick={reload}>{t.saveBar.reload}</button><button type="submit" id="save" className="primary" disabled={working || !online || missing || (!dirty && !isNew)}>{working ? t.saveBar.wait : isNew ? t.saveBar.saveNew : t.saveBar.save}</button></div></div>
      </form>
      {buy && <div role="tabpanel" id="panel-buy" aria-labelledby="tab-buy" hidden={tab !== 'buy'}>
        {buySeen && <BuyRulesPanel api={api} watchID={view.id} postcode={view.config.search.postcode} online={online} setDirty={setBuyDirty} roleLost={roleLost} />}
      </div>}
    </section>
    <aside className="status-panel" aria-labelledby="status-heading">
      <div className="status-heading"><h3 id="status-heading">{t.status.title}</h3><Badge state={state} /></div>
      <p className="watch-summary">{isNew ? t.status.isNew : t.status.summary(view.config.search.query)}</p>
      <dl><div><dt>{t.status.lastSuccess}</dt><dd>{format.time(runtime?.last_success_ms, true)}</dd></div><div><dt>{t.status.nextCheck}</dt><dd>{format.nextCheck(runtime)}</dd></div><div><dt>{t.status.saved}</dt><dd>{runtime?.products ?? 0}</dd></div><div><dt>{t.status.alerts}</dt><dd>{runtime?.sent_alerts ?? 0} / {runtime?.pending_alerts ?? 0}</dd></div></dl>
      <div className="monitor-actions"><button type="button" id="toggle-monitor" className="primary" disabled={disabled} onClick={monitor}>{runtime?.monitor_enabled ? t.status.pause : t.status.start}</button><button type="button" id="check-now" className="secondary" disabled={disabled || !!runtime?.busy || !!runtime?.blocked_reason || cooling} onClick={check}>{t.status.checkNow}</button></div>
      <p id="action-help" className="field-note">{isNew ? t.status.help.isNew : missing ? t.status.help.missing : stale ? t.status.help.stale : !online ? t.status.help.offline : dirty ? t.status.help.dirty : cooling ? t.status.help.cooling : t.status.help.ready}</p>
      {runtimeError && <p className="runtime-error">{runtimeError}</p>}
      {admin && runtime?.blocked_reason && <button type="button" id="resume" className="secondary" disabled={working || !online} onClick={resume}>{t.status.clearStop}</button>}
      <p role="status" className="field-note">{runtime?.last_result && !runtime.busy ? t.status.lastCheck(runtime.last_result.fetched, runtime.last_result.new, runtime.last_result.queued) : ''}</p>
      <div className="status-footer">{t.status.footer}</div>
    </aside>
  </div>;
}
