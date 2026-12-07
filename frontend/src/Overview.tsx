import { useCallback, useEffect, useRef, useState } from 'react';
import { Badge } from './Dashboard';
import { ListingLink, RiskPill } from './Deals';
import { listingURL } from './RiskCard';
import { Changes, HistoryPanel, shortDay, useHistory, type Range } from './History';
import { useT, type Messages } from './i18n';
import { Ruler } from './Ruler';
import { useWeek, WeekLine } from './Week';
import { BidChances, bidChances } from './Bids';
import { useFormat, type Format } from './i18n/format';
import { watchPath, type API, type DashboardView, type Deal, type DealsView, type ScamCheck, type ViewRules, type Watch } from './types';

export type Snapshot = { revision: number; data?: DealsView; error?: boolean };
export interface Snapshots { of: (watch: Watch) => Snapshot | undefined; retry: () => void }

// Saved observations per product, shared by Dashboard, Products and the Deals count.
// Opening or refreshing never asks Marktplaats for anything new.
export function useSnapshots(api: API, watches: Watch[], online: boolean): Snapshots {
  const [snapshots, setSnapshots] = useState<Record<string, Snapshot>>({});
  const [retry, setRetry] = useState(0);
  const [period, setPeriod] = useState(0);
  const watchesRef = useRef(watches); watchesRef.current = watches;
  const signature = JSON.stringify(watches.map(w => [w.id, w.revision, w.status.last_success_ms]));
  useEffect(() => { const timer = setInterval(() => setPeriod(n => n + 1), 30000); return () => clearInterval(timer); }, []);
  useEffect(() => {
    if (!online) return;
    let active = true;
    const queue = [...watchesRef.current];
    // Bound initial reads for larger watchlists. Status polling doesn't reload
    // deals unless a check finishes, settings change, or freshness needs updating.
    async function worker() {
      while (active && queue.length) {
        const watch = queue.shift()!;
        try {
          const result = await api<DealsView>(watchPath(watch.id) + '/deals?view=overview');
          if (active) setSnapshots(previous => ({ ...previous, [watch.id]: { revision: watch.revision, data: result } }));
        } catch {
          if (active) setSnapshots(previous => ({ ...previous, [watch.id]: { revision: watch.revision, data: previous[watch.id]?.revision === watch.revision ? previous[watch.id].data : undefined, error: true } }));
        }
      }
    }
    const workerCount = Math.min(4, queue.length);
    for (let i = 0; i < workerCount; i++) void worker();
    return () => { active = false; };
  }, [api, signature, online, retry, period]);
  const of = useCallback((watch: Watch) => snapshots[watch.id]?.revision === watch.revision ? snapshots[watch.id] : undefined, [snapshots]);
  const again = useCallback(() => setRetry(n => n + 1), []);
  return { of, retry: again };
}

// A pick has a price the deal rules count (a fixed one, or "Bieden vanaf" when
// an admin counts it: then the server sends no bid info), seen recently enough.
const currentPicks = (data?: DealsView) => data?.items.filter(d => d.facts.eligible && !d.stale && !d.product.reserved && !d.product.promoted && !d.bid
  && (d.product.price_type === 'FIXED' || d.product.price_type === 'MIN_BID') && d.product.price_cents !== null
  && Date.now() - d.last_seen_ms <= (data.rules?.fresh_minutes ?? 30) * 60 * 1000) ?? [];
// Likely scams stay listed but go last, and never count as the best price.
const ranked = (data?: DealsView) => { const picks = currentPicks(data); return [...picks.filter(d => d.scam?.level !== 'likely'), ...picks.filter(d => d.scam?.level === 'likely')]; };
export const bestPick = (data?: DealsView) => ranked(data).find(d => d.scam?.level !== 'likely');
// "New" means first seen after the previous visit; likely scams never count.
const isFresh = (deal: Deal, visit: number | null) => visit !== null && deal.first_seen_ms > visit && deal.scam?.level !== 'likely';
export const freshCount = (data: DealsView | undefined, visit: number | null) => ranked(data).filter(d => isFresh(d, visit)).length;
type Texts = Messages['overview'];
export const under = (difference: number, t: Texts, format: Format) => difference === 0 ? t.exactlyMax : (difference > 0 ? t.underMax : t.overMax)(format.euro(Math.abs(difference)));

// What a verdict rests on: the cheapest asking price, the median of comparable
// listings and how far under it the cheapest is.
export interface Pricing { price_cents: number; median_cents: number | null; below_median_percent: number; comparable_count: number }
export const pricing = (deal: Deal): Pricing => ({ price_cents: deal.product.price_cents!, median_cents: deal.median_cents, below_median_percent: deal.below_median_percent, comparable_count: deal.comparable_count });

// The verdict in plain words, and the numbers behind it. The homepage's pile
// (BargainPile.tsx) says the same.
export function verdict(p: Pricing, target: number | null, t: Texts) {
  const sharp = p.median_cents !== null && p.below_median_percent >= 10;
  if (target !== null && p.price_cents > target * 100) return sharp ? t.verdict.sharpOver : t.verdict.over;
  if (sharp) return t.verdict.sharp;
  if (target !== null) return t.verdict.budget;
  return p.median_cents !== null ? t.verdict.usual : t.verdict.cheapest;
}
export function explanation(p: Pricing, target: number | null, t: Texts, format: Format) {
  const facts = [
    target !== null && under(target * 100 - p.price_cents, t, format),
    p.median_cents !== null && (p.below_median_percent === 0 ? t.atMedian(p.comparable_count) : t.vsMedian(Math.abs(p.below_median_percent), p.below_median_percent > 0, p.comparable_count)),
  ].filter((fact): fact is string => !!fact);
  return t.cheapestIs(format.euro(p.price_cents), facts) + (p.median_cents === null ? t.tooFew : '');
}

// The good-deal stretch on the ruler: up to the deal rules' good deal (15%
// under the median unless an admin changed it), as the server marks a good
// deal (internal/deals). It starts at the cheapest listing, or a tenth of the
// median below its top when none is that cheap, so it never stretches the
// ruler far past the market; and never under the rules' too-good share (40%),
// where a price looks suspicious.
export function goodZone(median: number, prices: number[], goodPercent = 15, tooGoodPercent = 40) {
  const to = Math.round(median * (100 - goodPercent) / 100);
  const from = Math.max(Math.round(median * tooGoodPercent / 100), Math.min(...prices, to - Math.round(median * .1)));
  return from < to ? { from, to } : null;
}

// The market on the Liniaal (.impeccable/mockups/dashboard-schets.html): every
// listing that compares with the best pick as a tag, the cheapest orange, new
// ones ringed, the median and the good-deal stretch, and your max as the eyes.
// Dragging the eyes asks to save the new max; nothing changes until you do.
function MarketPanel({ watch, median, market, fresh, old, working, online, saveMax, rules }: {
  watch: Watch; median: number | null; market: number[]; fresh: number[]; old: number[]; working: boolean; online: boolean; rules?: ViewRules;
  saveMax?: (watch: Watch, euros: number) => void;
}) {
  const t = useT().overview.market, { euro } = useFormat();
  const target = watch.config.notifications.max_price_eur;
  const saved = target !== null ? Math.round(target * 100) : null;
  const [draft, setDraft] = useState<number | null>(null);
  // Another product, or a max saved here or elsewhere, starts from what is saved.
  // Reset while rendering, not in an effect: an effect runs just after the ruler
  // appears and would wipe a drag made in that first moment.
  const draftFor = `${watch.id}:${saved}`;
  const [shownFor, setShownFor] = useState(draftFor);
  if (shownFor !== draftFor) { setShownFor(draftFor); setDraft(null); }
  const value = draft ?? saved;
  const prices = market;
  const zone = median !== null ? goodZone(median, prices, rules?.good_deal_percent, rules?.too_good_percent) : null;
  const under = value !== null ? prices.filter(cents => cents <= value).length : 0;
  const changed = draft !== null && draft !== saved;
  return <section className="overview-market" aria-labelledby="market-title">
    <div className="history-head"><h4 id="market-title">{t.title}</h4><p className="overview-market-count">{t.listings(prices.length)}</p></div>
    <Ruler prices={prices} value={value} onChange={saveMax ? setDraft : undefined} best fresh={fresh} old={old}
      zones={zone ? [{ ...zone, label: t.goodDeal, kind: 'good' }] : []} median={median} medianLabel={cents => t.median(euro(cents))}
      pill={cents => t.yourMax(euro(cents))} label={t.slider} valueText={cents => t.yourMax(euro(cents))} />
    <p className="overview-market-note">{value === null ? (saveMax ? t.tapHint : null)
      : <><strong>{t.under(under, prices.length)}</strong>{t.underNow}{saveMax && <> <span>{t.dragHint}</span></>}</>}</p>
    {changed && saveMax && <div className="overview-market-save" role="group" aria-label={t.newMax(euro(draft))}>
      <span aria-live="polite">{t.newMax(euro(draft))}</span>
      <button type="button" className="secondary" onClick={() => setDraft(null)}>{t.reset}</button>
      <button type="button" className="primary" disabled={working || !online} onClick={() => saveMax(watch, Math.round(draft / 100))}>{t.save}</button>
    </div>}
  </section>;
}

// The product at the top of the overview and of Deals, when there is more than
// one: a native select, with the products that have news in a group of their own.
export function ProductPicker({ id, label, watches, value, fresh, choose }: {
  id: string; label: string; watches: Watch[]; value: string; fresh: (watch: Watch) => number; choose: (id: string) => void;
}) {
  const t = useT().overview;
  const option = (watch: Watch) => <option key={watch.id} value={watch.id}>{watch.config.search.query}</option>;
  const news = watches.filter(watch => fresh(watch) > 0), rest = watches.filter(watch => fresh(watch) === 0);
  // The name is drawn as text, so it takes its own width; the select lies on top, invisible.
  return <span className="product-picker">
    <label className="visually-hidden" htmlFor={id}>{label}</label>
    <span className="product-picker-name" aria-hidden="true">{watches.find(watch => watch.id === value)?.config.search.query}</span>
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M6 9l6 6 6-6" /></svg>
    <select id={id} value={value} onChange={event => choose(event.target.value)}>
      {news.length ? <><optgroup label={t.withNews}>{news.map(option)}</optgroup>{rest.length > 0 && <optgroup label={t.others}>{rest.map(option)}</optgroup>}</> : watches.map(option)}
    </select>
  </span>;
}

// One row of Te koop nu: a listing on sale, cheapest first. A saved pick
// brings its scam check and what the seller mentions.
interface SaleRow { id: string; title: string; url: string; city: string; price: number; firstSeen: number; deal?: Deal; scam?: ScamCheck }
const fromDeal = (deal: Deal): SaleRow => ({ id: deal.product.id, title: deal.product.title, url: deal.product.url, city: deal.product.city, price: deal.product.price_cents!, firstSeen: deal.first_seen_ms, deal, scam: deal.scam });
// Calendar days between a moment and today: 0 today, 1 yesterday.
const daysAgo = (ms: number, now = new Date()) => Math.round((new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime() - new Date(new Date(ms).setHours(0, 0, 0, 0)).getTime()) / 86400000);
// How many listings Te koop nu shows; the rest are on the product's page.
const SALE_ROWS = 6;

// The median of what is on sale, from as many listings as the server wants
// for its own median: a listing and 5 others (minComparables in internal/deals).
const medianOf = (prices: number[]) => {
  if (prices.length < 6) return null;
  const sorted = [...prices].sort((a, b) => a - b), mid = sorted.length >> 1;
  return sorted.length % 2 ? sorted[mid] : Math.round((sorted[mid - 1] + sorted[mid]) / 2);
};

function SaleItem({ row, max, fresh }: { row: SaleRow; max: number | null; fresh: boolean }) {
  const t = useT().overview, format = useFormat();
  const deal = row.deal, scam = row.scam, likely = scam?.level === 'likely';
  const days = daysAgo(row.firstSeen);
  const extras = deal?.facts.extras.map(extra => extra.replace(/ mentioned$/, '')) ?? [];
  const meta = [row.city, days < 1 ? t.sale.today : days === 1 ? t.sale.yesterday : t.sale.days(days), extras.length ? t.sale.with(extras.join(', ')) : ''].filter(Boolean).join(' · ');
  const url = listingURL(row.url);
  return <li className={'overview-pick' + (likely ? ' scam-likely' : '')}>
    <strong className="overview-pick-price">{format.euro(row.price)}</strong>
    <div className="overview-pick-info">
      <h5>{deal ? <ListingLink deal={deal} /> : url ? <a href={url} target="_blank" rel="noopener noreferrer">{row.title}</a> : row.title}{fresh && <span className="new-tag">{t.new}</span>}</h5>
      <p>{meta}</p>
      {scam && scam.level !== 'none' && <p className="overview-risk"><RiskPill scam={scam} /><span>{scam.ai?.summary || scam.reasons.slice(0, 2).join('; ')}</span>{likely && <span className="overview-risk-note">{t.notBest}</span>}</p>}
      {!!deal?.facts.warnings.length && <p className="overview-warning">{deal.facts.warnings.join(' · ')}</p>}
    </div>
    {max !== null && row.price <= max && !likely && <span className="overview-pick-tag at-target">{t.tags.atTarget}</span>}
  </li>;
}

// The dashboard: one product at the full width, picked at the top when there
// are more. First four figures, then the market on the ruler, then what is on
// sale beside the lowest price per day, and Biedkans. The list of products lives on Producten.
export function Overview({ api, data, snapshots, visit, online, working, selectedID, select, action, refresh, saveMax }: {
  api: API; data: DashboardView | null; snapshots: Snapshots; visit: number | null; online: boolean; working: boolean; selectedID: string;
  select: (id: string) => void; action: (id: string, action: string) => void; refresh: () => void;
  // Saves a max dragged on the ruler; without it the ruler only shows.
  saveMax?: (watch: Watch, euros: number) => void;
}) {
  const t = useT().overview, format = useFormat();
  const watches = data?.watches ?? [];
  const selected = watches.find(w => w.id === selectedID) ?? watches[0];
  useEffect(() => {
    if (selected && selectedID !== selected.id) select(selected.id);
  }, [selected?.id, selectedID, select]);
  const [range, setRange] = useState<Range>(30);
  const history = useHistory(api, selected, range, online);
  const snapshot = selected ? snapshots.of(selected) : undefined;
  const picks = ranked(snapshot?.data);
  const best = bestPick(snapshot?.data);
  const target = selected?.config.notifications.max_price_eur ?? null;
  const max = target !== null ? Math.round(target * 100) : null;
  const blocked = !!data?.shared.blocked_reason;
  const errors = watches.some(w => snapshots.of(w)?.error);
  const fresh = freshCount(snapshot?.data, visit);
  const query = selected?.config.search.query ?? '';
  // Without its endpoint (an older server) the history panels stay away.
  const showHistory = !history.error;
  const week = useWeek(api, watches, online);
  // What is on sale: the market, with the saved picks' checks on the listings
  // they are; an older server has no market, so then the picks.
  const listings = snapshot?.data?.market ?? [];
  const saved = new Map(picks.map(deal => [deal.product.id, deal]));
  const rows: SaleRow[] = listings.length
    ? listings.map(l => ({ id: l.id, title: l.title, url: l.url, city: l.city, price: l.price_cents, firstSeen: l.first_seen_ms, deal: saved.get(l.id), scam: saved.get(l.id)?.scam ?? l.scam }))
    : picks.filter(deal => deal.scam?.level !== 'likely').map(fromDeal);
  // Likely scams stay off the market; they come last, marked.
  const suspicious = picks.filter(deal => deal.scam?.level === 'likely' && !rows.some(row => row.id === deal.product.id)).map(fromDeal);
  const prices = rows.map(row => row.price);
  // A saved pick follows the server's median, also when that has none yet.
  const median = best ? best.median_cents : medianOf(prices);
  const cheapest = rows[0];
  // How far under the usual price the cheapest is, rounded down as the server does.
  const below = cheapest && median !== null ? Math.floor((median - cheapest.price) * 100 / median) : 0;
  const under = max !== null ? prices.filter(cents => cents <= max).length : 0;
  // New, as everywhere (the status line, the Producten tab): a saved pick first seen since the last visit.
  const isNew = (row: SaleRow) => !!row.deal && isFresh(row.deal, visit);
  const chances = bidChances(listings, max, snapshot?.data?.rules);
  const lowest = history.data?.lowest ?? null;
  const lastDay = history.data?.days[history.data.days.length - 1]?.day;
  const s = t.stats;
  const stats: { label: string; value: string; note?: string; busy?: boolean }[] = [
    { label: s.cheapest, value: cheapest ? format.euro(cheapest.price) : '—',
      note: cheapest ? [below >= 1 ? s.belowUsual(below) : '', cheapest.city].filter(Boolean).join(' · ') : undefined },
    { label: s.usual, value: median !== null ? format.euro(median) : '—',
      note: median !== null ? s.compared(best?.median_cents != null ? best.comparable_count : prices.length) : prices.length ? s.forSale(prices.length) : undefined },
    { label: s.underMax, value: max === null || !prices.length ? '—' : s.of(under, prices.length),
      note: max === null ? s.noMax : !cheapest ? s.max(format.euro(max)) : cheapest.price === max ? s.atMax : under ? s.under(format.euro(max - cheapest.price)) : s.over(format.euro(cheapest.price - max)) },
  ];
  if (showHistory) stats.push({ label: t.history.lowestIn(t.history.ranges[history.range]), value: lowest ? format.euro(lowest.cents) : '—',
    note: lowest ? lowest.day === lastDay && lowest.cents === history.data?.now_cents ? t.history.thatsNow : shortDay(lowest.day, format) : undefined, busy: history.loading });
  return <section className="overview" aria-label={t.label}>
    {blocked && <p className="runtime-error" role="status">{t.allStopped(data?.shared.blocked_reason ?? '')}</p>}
    {errors && <p className="runtime-error" role="alert">{t.refreshFailed}</p>}
    {week && <WeekLine week={week} select={select} />}
    {selected && <section id="product-overview" className="overview-detail" aria-label={t.overviewFor(query)} aria-busy={!snapshot?.data && !snapshot?.error && online}>
      <div className="overview-head">
        <div className="overview-title">
          <h3 id="overview-product-title" className={'overview-name' + (watches.length > 1 ? ' visually-hidden' : '')}>{query}</h3>
          {watches.length > 1 && <ProductPicker id="overview-product" label={t.picker} watches={watches} value={selected.id} fresh={watch => freshCount(snapshots.of(watch)?.data, visit)} choose={select} />}
          <p className="overview-check"><Badge state={selected.status.state} />{fresh > 0 && <span className="new-tag">{t.freshCount(fresh)}</span>}
            <span>{selected.status.last_success_ms ? t.checked(format.ago(selected.status.last_success_ms)) : t.notChecked}</span>
            {target !== null && <span>{format.priceRule(selected.config)}</span>}
            <span>{format.area(selected.config)}</span></p>
        </div>
        <div className="overview-actions">
          <button type="button" className="quiet-button overview-action" disabled={working} onClick={() => { refresh(); snapshots.retry(); }}><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M20 11a8 8 0 1 0-2.3 5.7 M20 4v7h-7" /></svg>{t.refresh}</button>
          <button type="button" className="quiet-button overview-action" disabled={working || !online} onClick={() => action(selected.id, 'product')}><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M3 12V4h8l9 9-8 8z M7.5 7.5h.01" /></svg>{t.allDeals}</button>
          <button type="button" className="quiet-button overview-action" disabled={working || !online} onClick={() => action(selected.id, 'edit')}><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M4 20h4L19 9l-4-4L4 16z M13.5 6.5l4 4" /></svg>{t.editProduct}</button>
        </div>
      </div>
      {(selected.status.last_action_error || selected.status.last_error || selected.status.blocked_reason) && <p className="runtime-error">{selected.status.blocked_reason || selected.status.last_action_error || selected.status.last_error}</p>}
      <dl className="overview-stats">{stats.map(stat => <div key={stat.label} aria-busy={stat.busy}><dt>{stat.label}</dt><dd className="overview-stat-value">{stat.value}</dd>{stat.note && <dd className="overview-stat-note">{stat.note}</dd>}</div>)}</dl>
      {prices.length > 0 && <MarketPanel watch={selected} median={median} market={prices} fresh={rows.filter(isNew).map(row => row.price)} old={chances.map(chance => chance.listing.price_cents)} working={working} online={online} saveMax={saveMax} rules={snapshot?.data?.rules} />}
      <div className={'overview-lower' + (showHistory ? '' : ' single')}>
        <section className="overview-listings" aria-labelledby="sale-title">
          <div className="overview-section-heading"><h4 id="sale-title">{t.sale.title}</h4>{rows.length > 0 && <p>{fresh ? t.newSince(fresh) : t.lowestFirst}</p>}</div>
          {rows.length || suspicious.length
            ? <ul className="overview-picks">{[...rows.slice(0, SALE_ROWS), ...suspicious].map(row => <SaleItem key={row.id} row={row} max={max} fresh={isNew(row)} />)}</ul>
            : <p className="overview-none">{snapshot?.error ? t.loadFailed : !snapshot?.data ? online ? t.sale.loading : t.waiting : t.sale.none}</p>}
          {rows.length > SALE_ROWS && <button type="button" className="link-button overview-more" disabled={working || !online} onClick={() => action(selected.id, 'product-all')}>{t.sale.more}</button>}
        </section>
        {showHistory && <div className="overview-side">
          <HistoryPanel history={history} max={target} range={range} setRange={setRange} />
          {!!history.data?.events.length && <Changes events={history.data.events} />}
        </div>}
      </div>
      {max !== null && <BidChances chances={chances} max={max} days={snapshot?.data?.rules?.chance_days} />}
      {snapshot?.data?.truncated && <p className="notice">{t.truncated}</p>}
    </section>}
  </section>;
}
