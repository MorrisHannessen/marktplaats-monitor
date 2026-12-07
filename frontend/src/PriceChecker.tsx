import { useEffect, useRef, useState } from 'react';
import { runPriceCheck } from './api';
import type { API, DashboardView, PriceRange } from './types';
import { useT } from './i18n';
import { useFormat } from './i18n/format';

interface Span { low_cents: number; high_cents: number }
interface Bid { cents: number; at_ms: number }
// A listing: a fixed price, "Bieden vanaf" (MIN_BID) or "Bieden" without an
// amount (FAST_BID). A bid listing's bids are read after the price
// (bid_state). Checks stored before the bids lack the newer fields.
interface PriceItem {
  id: string; title: string; url: string; price_cents: number | null; price_type?: string; city?: string;
  extras?: { key: string; text: string }[];
  bid_state?: 'waiting' | 'read' | 'unread'; bids?: Bid[]; bid_count?: number;
}
interface PriceGroup {
  label: string; items: PriceItem[]; unpriced?: PriceItem[];
  outliers: number; median_cents: number | null; common: Span | null; ranges: PriceRange[]; note: string;
}
interface PriceCheck { query: string; checked_ms: number; fetched: number; excluded: number; groups: PriceGroup[]; bids_waiting?: boolean }
type Kind = 'all' | 'fixed' | 'bids';

// A bid from the last three days is recent ("Vers bod").
const FRESH_BID_MS = 3 * 24 * 60 * 60 * 1000;
const isBid = (item: PriceItem) => item.price_type === 'MIN_BID' || item.price_type === 'FAST_BID';
const topBid = (item: PriceItem) => item.bids?.[0];

// The price checker (.impeccable/mockups/prijscheck-bieden-schets.html): the
// version chips, the usual price, and the listings with what comes with them
// and, for bid listings, the highest bid. A bid listing opens a sheet with its
// bids. From 1100px the listings stand beside the price.
export function PriceChecker({ api, data, online }: { api: API; data: DashboardView | null; online: boolean }) {
  const all = useT();
  const t = all.priceChecker;
  const { euro, time, ago } = useFormat();
  const rangeText = (range: Span) => `${euro(range.low_cents)} – ${euro(range.high_cents)}`;
  const [query, setQuery] = useState('');
  const [result, setResult] = useState<PriceCheck | null>(null);
  const [groupIndex, setGroupIndex] = useState(0);
  const [kind, setKind] = useState<Kind>('all');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [open, setOpen] = useState<PriceItem | null>(null);
  const pending = useRef(false);
  // Which check the page shows: bids that arrive for an older one are dropped.
  const generation = useRef(0);
  useEffect(() => () => { generation.current++; }, []);
  const group = result?.groups[groupIndex];
  const blocked = data?.shared.blocked_reason;
  const cooling = (data?.shared.next_request_ms ?? 0) > Date.now();
  const changeQuery = (value: string) => { generation.current++; setQuery(value); setResult(null); setError(''); };

  async function check(event: React.FormEvent) {
    event.preventDefault();
    if (pending.current) return;
    const product = query.trim();
    if (product.length < 2) { setError(t.tooShort); return; }
    const mine = ++generation.current;
    pending.current = true; setBusy(true); setError(''); setResult(null);
    const later = (next: PriceCheck) => {
      if (generation.current !== mine) return false;
      setResult(next);
      return true;
    };
    try {
      const first = await runPriceCheck<PriceCheck>(api, product, later);
      // The first version that has a price; the server puts the most listings first.
      if (generation.current === mine) { setResult(first); setGroupIndex(Math.max(0, first.groups.findIndex(g => g.common))); setKind('all'); }
    }
    catch (err) { setError(err instanceof Error ? err.message : all.common.somethingWrong); }
    finally { pending.current = false; setBusy(false); }
  }

  // The sheet shows the listing as the latest check has it, bids and all.
  const shown = open && result ? result.groups.flatMap(g => [...g.items, ...(g.unpriced ?? [])]).find(item => item.id === open.id) ?? open : open;
  const listed = group ? [...group.items, ...(group.unpriced ?? [])] : [];
  const counts = { all: listed.length, fixed: listed.filter(item => !isBid(item)).length, bids: listed.filter(isBid).length };
  const rows = listed.filter(item => kind === 'all' || (kind === 'bids') === isBid(item));

  const price = (item: PriceItem) => item.price_type === 'FAST_BID' || item.price_cents === null
    ? <span className="price-item-amount is-word">{t.bidOnly}</span>
    : <span className="price-item-amount">{item.price_type === 'MIN_BID' && <small>{t.from}</small>}{euro(item.price_cents)}</span>;
  const meta = (item: PriceItem) => {
    if (!isBid(item)) return [item.city, t.fixedPrice].filter(Boolean).join(' · ');
    if (item.bid_state === 'waiting') return t.bidWaiting;
    if (item.bid_state !== 'read') return t.bidUnread;
    const top = topBid(item);
    return top ? t.topBid(euro(top.cents), ago(top.at_ms)) : t.noBid;
  };
  const tags = (item: PriceItem) => {
    const top = topBid(item);
    const out: { text: string; className: string }[] = [];
    if (top) out.push(Date.now() - top.at_ms <= FRESH_BID_MS ? { text: t.freshBid, className: 'is-fresh' } : { text: t.oldBid, className: '' });
    for (const extra of item.extras ?? []) if (extra.text) out.push({ text: extra.text, className: 'is-extra' });
    return out;
  };
  const row = (item: PriceItem) => {
    const body = <>
      {price(item)}
      <span className="price-item-text">
        <span className="price-item-title">{item.title}</span>
        <span className="price-item-meta">{meta(item)}</span>
        {tags(item).length > 0 && <span className="price-item-tags">{tags(item).map(tag => <span key={tag.text} className={'price-item-tag ' + tag.className}>{tag.text}</span>)}</span>}
      </span>
    </>;
    return <li key={item.id}>{isBid(item)
      ? <button type="button" className="price-item" aria-haspopup="dialog" onClick={() => setOpen(item)}>{body}</button>
      : <a className="price-item" href={item.url} target="_blank" rel="noreferrer">{body}</a>}</li>;
  };

  return <section className="price-checker" aria-label={t.label}>
    <form onSubmit={check} className="price-check-form">
      <div className="field"><label htmlFor="price-product">{t.product}</label>
        <input id="price-product" value={query} onChange={event => changeQuery(event.target.value)} disabled={busy} required minLength={2} maxLength={150} placeholder={t.placeholder} aria-describedby="price-product-help price-check-error" />
        <p id="price-product-help" className="field-note">{t.productHelp}</p>
      </div>
      <button type="submit" className="primary" disabled={busy || !online || !!blocked} aria-describedby="price-check-availability">{busy ? t.checking : t.check}</button>
    </form>
    {!!data?.watches.length && <div className="price-shortcuts" aria-label={t.shortcuts}><span className="muted">{t.fromProducts}</span>{data.watches.map(watch => <button type="button" className="secondary" key={watch.id} disabled={busy} onClick={() => changeQuery(watch.config.search.query)}>{watch.config.search.query}</button>)}</div>}
    <p id="price-check-availability" className="field-note">{!online ? t.offline : blocked ? t.blocked(blocked) : cooling ? t.cooling(time(data?.shared.next_request_ms)) : t.ready}</p>
    <div id="price-check-error" role="alert">{error}</div>
    <div role="status">{busy && <p className="empty-note">{t.waiting}</p>}</div>
    {result ? <div className="price-check-result">
      <div className="price-result-heading"><h3>{t.pricesFor(result.query)}</h3><span className="field-note">{t.checked(time(result.checked_ms))}</span></div>
      <p className="muted">{t.counts(result.fetched, result.excluded)}</p>
      {result.groups.length > 0 && group ? <div className="price-result-columns">
        <div className="price-result-summary">
          {result.groups.length > 1 && <div className="price-versions" role="group" aria-label={t.versions}>
            {result.groups.map((variant, index) => <button type="button" key={variant.label} aria-pressed={index === groupIndex}
              onClick={() => { setGroupIndex(index); setKind('all'); }}>{variant.label} <span>{variant.items.length + (variant.unpriced?.length ?? 0)}</span></button>)}
          </div>}
          <div aria-live="polite">
            {group.common && group.median_cents !== null ? <>
              <p className="price-usual">{t.usual}</p>
              <p className="price-usual-amount">{rangeText(group.common)}</p>
              <p className="price-usual-basis">{t.basis(group.items.length, euro(group.median_cents))}</p>
              <details className="price-offers"><summary>{t.offers}</summary>
                <dl className="price-ranges">{group.ranges.map(range => <div key={range.kind}><dt>{range.label}</dt><dd><strong>{rangeText(range)}</strong><p>{range.explanation}</p></dd></div>)}</dl>
                <p className="field-note">{t.guide}</p>
              </details>
            </> : <p className="empty-note">{group.note}</p>}
            {group.outliers > 0 && <p className="field-note">{t.outliers(group.outliers)}</p>}
          </div>
          <details className="price-method"><summary>{t.method}</summary>{t.methodText.map(text => <p key={text}>{text}</p>)}</details>
        </div>
        <div className="price-result-list">
          <h4 className="visually-hidden">{t.listings}</h4>
          <div className="price-kinds" role="group" aria-label={t.listings}>
            {(['all', 'fixed', 'bids'] as const).map(which => <button type="button" key={which} aria-pressed={kind === which} onClick={() => setKind(which)}>{t[which]} {counts[which]}</button>)}
          </div>
          {rows.length ? <ul className="price-items">{rows.map(row)}</ul> : <p className="empty-note">{t.noneHere}</p>}
        </div>
      </div> : <p className="empty-note">{t.none}</p>}
    </div> : !busy && <div className="price-check-intro"><h3>{t.introTitle}</h3><p>{t.intro}</p></div>}
    <BidSheet item={shown} close={() => setOpen(null)} />
  </section>;
}

// The sheet of one bid listing: what the seller asks, the highest bid, and
// the bids before it.
function BidSheet({ item, close }: { item: PriceItem | null; close: () => void }) {
  const t = useT().priceChecker;
  const { euro, ago } = useFormat();
  const dialog = useRef<HTMLDialogElement>(null);
  const opener = useRef<Element | null>(null);
  const isOpen = !!item;
  useEffect(() => {
    const sheet = dialog.current;
    if (isOpen && sheet && !sheet.open && typeof sheet.showModal === 'function') { opener.current = document.activeElement; sheet.showModal(); }
    if (!isOpen && sheet?.open) sheet.close();
  }, [isOpen]);
  const done = () => { if (dialog.current?.open) dialog.current.close(); close(); (opener.current as HTMLElement | null)?.focus?.(); };
  const top = item?.bids?.[0];
  const more = item ? (item.bid_count ?? 0) - (item.bids?.length ?? 0) : 0;
  return <dialog ref={dialog} className="add-sheet price-bid-sheet" aria-labelledby="price-bid-title" onClose={close}
    onCancel={event => { event.preventDefault(); done(); }} onClick={event => { if (event.target === event.currentTarget) done(); }}>
    {item && <div className="add-sheet-body">
      <h2 id="price-bid-title">{item.title}</h2>
      <div className="price-bid-figures">
        <div><span>{t.sheetFrom}</span><strong>{item.price_type === 'MIN_BID' && item.price_cents !== null ? euro(item.price_cents) : t.bidOnly}</strong></div>
        <div className={top ? 'is-top' : ''}><span>{t.sheetTop}</span><strong>{top ? euro(top.cents) : '–'}</strong>
          <em>{top ? ago(top.at_ms) : item.bid_state === 'waiting' ? t.bidWaiting : item.bid_state === 'read' ? t.noBid : t.bidUnread}</em></div>
      </div>
      {!!item.bids?.length && <ul className="price-bid-list">{item.bids.map((bid, i) => <li key={`${bid.at_ms}-${i}`}><b>{euro(bid.cents)}</b><span>{ago(bid.at_ms)}</span></li>)}</ul>}
      {more > 0 && <p className="field-note">{t.moreBids(more)}</p>}
      <a className="button-link price-bid-open" href={item.url} target="_blank" rel="noreferrer">{t.open}</a>
      <button type="button" className="secondary" onClick={done}>{t.close}</button>
    </div>}
  </dialog>;
}
