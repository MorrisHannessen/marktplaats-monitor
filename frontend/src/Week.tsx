import { Fragment, useEffect, useRef, useState } from 'react';
import { describe, when } from './History';
import { useT } from './i18n';
import { useFormat } from './i18n/format';
import type { API, WeekEvent, WeekView, Watch } from './types';

type Kind = 'found' | 'price_drop' | 'scam_hidden';
const kinds: readonly Kind[] = ['found', 'price_drop', 'scam_hidden'];
const count = (week: WeekView, kind: Kind) => kind === 'found' ? week.found : kind === 'price_drop' ? week.price_drops : week.scam_hidden;

// Finished checks read the week again at most this often: the server reads
// the history of every product for it.
const WEEK_REFRESH_MS = 5 * 60 * 1000;

// What changed across the account's products in the last seven days (GET
// /api/week), read again when a product changes, and after checks finish at
// most every five minutes. Without the endpoint (an older server) the line
// stays away; offline it keeps the last week it read.
export function useWeek(api: API, watches: Watch[], online: boolean) {
  const checked = Math.max(0, ...watches.map(w => w.status.last_success_ms));
  const key = JSON.stringify([watches.map(w => [w.id, w.revision]), Math.floor(checked / WEEK_REFRESH_MS)]);
  const [week, setWeek] = useState<WeekView | null>(null);
  useEffect(() => {
    if (!online || !watches.length) return;
    let active = true;
    api<WeekView>('/api/week')
      .then(data => { if (active && Array.isArray(data?.events)) setWeek(data); })
      .catch(() => { /* the line stays as it was */ });
    return () => { active = false; };
  }, [api, key, online]); // eslint-disable-line react-hooks/exhaustive-deps
  return watches.length ? week : null;
}

// The dashboard's first line (.impeccable/mockups/dashboard-schets.html):
// "Deze week: 8 nieuwe vondsten, 3 prijsdalingen en 2 verdachte weggelaten."
// Each number opens a sheet with those changes, over all products; a row
// there opens its product on the dashboard.
export function WeekLine({ week, select }: { week: WeekView; select: (id: string) => void }) {
  const t = useT().overview.week, changes = useT().overview.changes, format = useFormat();
  const [kind, setKind] = useState<Kind | null>(null);
  const dialog = useRef<HTMLDialogElement>(null);
  const opener = useRef<HTMLElement | null>(null);
  useEffect(() => {
    const sheet = dialog.current;
    if (kind && sheet && !sheet.open && typeof sheet.showModal === 'function') sheet.showModal();
  }, [kind]);
  const close = (focus = true) => {
    if (dialog.current?.open) dialog.current.close();
    setKind(null);
    if (focus) opener.current?.focus();
  };
  const open = (which: Kind, button: HTMLButtonElement) => { opener.current = button; setKind(which); };

  const quiet = !kinds.some(which => count(week, which) > 0);
  const part = (which: Kind) => {
    const n = count(week, which), label = t.counts[which](n);
    return n ? <button type="button" className="link-button" aria-haspopup="dialog" onClick={event => open(which, event.currentTarget)}>{label}</button> : label;
  };
  const rows: WeekEvent[] = kind ? week.events.filter(event => event.kind === kind) : [];
  const shown = kind ? count(week, kind) : 0;
  // A quiet week says nothing: the figures below already show the market.
  return <>
    {!quiet && <p className="week-line">{t.line(part('found'), part('price_drop'), part('scam_hidden')).map((piece, i) => <Fragment key={i}>{piece}</Fragment>)}</p>}
    {/* Always there, so a sheet the browser closes by itself (onClose) opens again next time. */}
    <dialog ref={dialog} className="add-sheet week-sheet" aria-labelledby="week-sheet-title" onClose={() => setKind(null)}
      onCancel={event => { event.preventDefault(); close(); }} onClick={event => { if (event.target === event.currentTarget) close(); }}>
      {kind && <div className="add-sheet-body">
        <div><h2 id="week-sheet-title">{t.counts[kind](shown)}</h2><p className="week-sheet-note">{rows.length < shown ? t.newest(rows.length) : t.allProducts}</p></div>
        <ul className="week-changes">{rows.map(event => {
          const [what, detail] = describe(event, changes, format);
          return <li key={`${event.watch_id}:${event.kind}:${event.item_id}:${event.at_ms}`}>
            <button type="button" onClick={() => { close(false); select(event.watch_id); document.getElementById('product-overview')?.scrollIntoView?.({ block: 'start' }); }}>
              <span className="changes-when">{when(event.at_ms, format, changes.yesterday)}</span>
              <span className="changes-what">{what}<span>{detail}</span><span className="week-product">{event.query}</span></span>
            </button>
          </li>;
        })}</ul>
        <button type="button" className="secondary" onClick={() => close()}>{t.close}</button>
      </div>}
    </dialog>
  </>;
}
