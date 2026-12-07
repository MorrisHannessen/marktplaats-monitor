import { useRef, type ReactNode } from 'react';
import type { BadgeState, DashboardView, Watch } from './types';
import { bestPick, freshCount, under, type Snapshots } from './Overview';
import { useT, type Messages } from './i18n';
import { useFormat, type Format } from './i18n/format';

export function Badge({ state }: { state: BadgeState }) {
  const format = useFormat();
  const tone = state === 'stopped' ? ' blocked' : state === 'queued' || state === 'waiting' || state === 'checking' ? ' running' : '';
  const stateClass = ` state-${state}`;
  return <span className={`badge${tone}${stateClass}`}>{format.state(state)}</span>;
}
function statusText(watch: Watch, t: Messages['dashboard'], format: Format) {
  const state = watch.status.state;
  if (state === 'checking') return t.checking;
  if (state === 'paused' || state === 'stopped') return format.state(state);
  return watch.status.last_success_ms ? t.activeChecked(format.ago(watch.status.last_success_ms)) : t.activeNotChecked;
}
function WatchRow({ watch, snapshots, visit, disabled, action }: { watch: Watch; snapshots: Snapshots; visit: number | null; disabled: boolean; action: (id: string, action: string) => void }) {
  const { dashboard: t, overview } = useT(), format = useFormat();
  const menu = useRef<HTMLDetailsElement>(null);
  const query = watch.config.search.query, enabled = watch.config.monitor.enabled;
  const snap = snapshots.of(watch), best = bestPick(snap?.data), fresh = freshCount(snap?.data, visit);
  const max = watch.config.notifications.max_price_eur;
  const error = watch.status.last_action_error || watch.status.last_error;
  const cooling = watch.status.next_poll_ms > Date.now();
  const run = (name: string) => { if (menu.current) menu.current.open = false; action(watch.id, name); };
  // One card: what it is and how it's doing, and the cheapest price. Tapping
  // it opens the product's own page with its deals; the rest is in the ⋯ menu.
  return <article className={'watch-row' + (enabled ? ' active' : '')} aria-label={query}>
    <div className="watch-main">
      <h4 className="watch-title"><button type="button" className="watch-open" title={t.openProduct} disabled={disabled} onClick={() => action(watch.id, 'product')}>{query}</button></h4>
      <p className="watch-state"><span className={`watch-dot state-${watch.status.state}`} aria-hidden="true" /><span className="watch-status">{statusText(watch, t, format)}</span>{fresh > 0 && <span className="new-tag">{t.fresh(fresh)}</span>}</p>
      <p className="watch-meta">{format.priceRule(watch.config)} · {format.area(watch.config)}</p>
      {error && <p className="card-error">{error}</p>}
    </div>
    <div className="watch-side">
      {best ? <><strong className="watch-best">{format.euro(best.product.price_cents!)}</strong><span>{max !== null ? under(max * 100 - best.product.price_cents!, overview, format) : t.cheapestNow}</span></>
        : <><strong className="watch-none">{snap?.error ? t.unavailable : !snap?.data ? t.loading : max !== null ? t.nothingUnderMax : t.nothingFound}</strong><span>{enabled ? t.keepLooking : t.turnOn}</span></>}
    </div>
    <details className="row-menu watch-menu" ref={menu} onKeyDown={event => { if (event.key === 'Escape' && menu.current?.open) { menu.current.open = false; menu.current.querySelector('summary')?.focus(); } }}>
      <summary aria-label={t.moreActions(query)}><svg viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><circle cx="5" cy="12" r="1.8" /><circle cx="12" cy="12" r="1.8" /><circle cx="19" cy="12" r="1.8" /></svg></summary>
      <div className="row-menu-list">
        <button type="button" role="switch" className="menu-switch" aria-checked={enabled} aria-label={t.follow(query)} data-watch-id={watch.id} data-watch-action="toggle" disabled={disabled} onClick={() => action(watch.id, 'toggle')}>{t.following}<span className="menu-switch-track" aria-hidden="true" /></button>
        <button type="button" aria-label={t.editLabel(query)} disabled={disabled} onClick={() => run('edit')}>{t.edit}</button>
        <button type="button" disabled={disabled || !enabled || watch.status.state === 'checking' || watch.status.state === 'stopped' || cooling} onClick={() => run('check')}>{t.checkNow}</button>
        <button type="button" className="danger-text" aria-label={t.archiveLabel(query)} disabled={disabled} onClick={() => run('archive')}>{t.archive}</button>
      </div>
    </details>
  </article>;
}
// A normal account follows one product at a time (#15). At its limit a new
// product replaces the one it follows: replaceable is that one, when there is
// exactly one to replace.
export const atLimit = (data: DashboardView | null) => !!data && data.limit != null && data.watches.length >= data.limit;
export const replaceable = (data: DashboardView | null): Watch | null => data && atLimit(data) && data.watches.length === 1 ? data.watches[0] : null;

// The product rows, grouped by active and paused, closed by the add box.
export function Products({ data, snapshots, visit, working, online, action, archive, undo, add }: {
  data: DashboardView | null; snapshots: Snapshots; visit: number | null; working: boolean; online: boolean;
  action: (id: string, action: string) => void; archive: { query: string } | null; undo: () => void; add?: ReactNode;
}) {
  const t = useT().dashboard;
  const active = data?.watches.filter(w => w.config.monitor.enabled) ?? [];
  const paused = data?.watches.filter(w => !w.config.monitor.enabled) ?? [];
  const blocked = !!data?.shared.blocked_reason;
  const row = (w: Watch) => <WatchRow key={w.id} watch={w} snapshots={snapshots} visit={visit} disabled={working || !online} action={action} />;
  return <section id="dashboard" aria-label={t.products} aria-busy={!data && online}>
    <p id="dashboard-count" className="dashboard-count" role="status">{data ? t.count(active.length, data.watches.length, data.limit) : t.loadingProducts}</p>
    {data?.limit != null && <p className="dashboard-limit">{t.oneAtATime}</p>}
    {archive && <div id="archive-feedback" className="archive-feedback" role="status"><span>{t.archived(archive.query)}</span><button type="button" id="undo-archive" className="secondary" disabled={working || !online} onClick={undo}>{t.undo}</button></div>}
    <section aria-labelledby="active-heading"><h3 id="active-heading" className="list-heading">{t.active} <span>{active.length}</span></h3><div className="watch-grid">{active.map(row)}</div>
      {data && !active.length && <p className={'empty-note' + (!data.watches.length ? ' large' : '')}>{data.watches.length ? t.nothingRunning : t.empty}</p>}
    </section>
    {paused.length > 0 && <section id="paused-section" aria-labelledby="paused-heading"><h3 id="paused-heading" className="list-heading">{t.paused} <span>{paused.length}</span></h3><div className="watch-grid">{paused.map(row)}</div></section>}
    {add && data && <div className="products-add">{add}</div>}
    <p id="shared-notice" className={'queue-note' + (blocked ? ' blocked' : '')}>{blocked ? t.allStopped(data?.shared.blocked_reason ?? '') : data?.limit != null ? t.queueShared : t.queue(data?.shared.gap_seconds)}</p>
  </section>;
}
