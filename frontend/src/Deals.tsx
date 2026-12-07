import { useEffect, useId, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { watchPath, type API, type Deal, type DealsView, type ScamCheck } from './types';
import { useT } from './i18n';
import { useFormat } from './i18n/format';
import { listingURL, RiskCard, scamPercent } from './RiskCard';

const hideScamsKey = 'hide-likely-scams';
// Storage can be unavailable (private windows, tests); the toggle then resets per visit.
const readFlag = (key: string) => { try { return window.localStorage.getItem(key) === '1'; } catch { return false; } };
const writeFlag = (key: string, on: boolean) => { try { window.localStorage.setItem(key, on ? '1' : '0'); } catch { /* not persisted */ } };
const listItems = (items: string[]) => <ul>{items.map(item => <li key={item}>{item}</li>)}</ul>;

export function RiskPill({ scam }: { scam: ScamCheck }) {
  const t = useT().deals;
  return <span className={`risk-pill ${scam.level}`} title={scam.ai?.summary || scam.reasons.join('; ') || undefined}>{t.levels[scam.level]} · {scamPercent(scam)}%</span>;
}

// A listing title that warns once more before opening a likely scam on Marktplaats.
export function ListingLink({ deal }: { deal: Deal }) {
  const t = useT().deals;
  const dialog = useRef<HTMLDialogElement>(null);
  const heading = useId();
  const [warning, setWarning] = useState(false);
  useEffect(() => { if (warning) dialog.current?.showModal(); }, [warning]);
  const url = listingURL(deal.product.url), scam = deal.scam, title = deal.product.title;
  if (!url) return <>{title}</>;
  if (scam?.level !== 'likely') return <a href={url} target="_blank" rel="noopener noreferrer">{title}</a>;
  const reasons = (scam.ai?.reasons.length ? scam.ai.reasons : scam.reasons).slice(0, 3);
  const close = () => { dialog.current?.close(); setWarning(false); };
  return <>
    <a href={url} target="_blank" rel="noopener noreferrer" onClick={event => { event.preventDefault(); setWarning(true); }}>{title}</a>
    {warning && createPortal(<dialog ref={dialog} className="scam-dialog" aria-labelledby={heading} onClose={() => setWarning(false)}>
      <span className="risk-pill likely">{t.levels.likely} · {scamPercent(scam)}%</span>
      <h2 id={heading}>{t.scamTitle}</h2>
      {scam.ai?.summary && <p>{scam.ai.summary}</p>}
      {reasons.length > 0 && listItems(reasons)}
      <p>{t.payWarning} {t.pickUp}</p>
      <div className="button-group"><a className="button-link" href={url} target="_blank" rel="noopener noreferrer" onClick={close}>{t.openAnyway}</a><button type="button" className="primary" autoFocus onClick={close}>{t.back}</button></div>
    </dialog>, document.body)}
  </>;
}

// A new check is a new card, which plays again.
const scamKey = (scam: ScamCheck) => [scam.level, scam.percent, scam.ai?.checked_ms ?? 0, scam.reasons.length].join(':');
export function DealRow({ deal }: { deal: Deal }) {
  const t = useT().deals, { euro, time } = useFormat();
  const p = deal.product, bid = deal.bid;
  const badge = deal.scam?.level === 'likely' ? t.levels.likely : !deal.facts.eligible ? t.badges.review : deal.stale ? t.badges.stale : p.reserved ? t.badges.reserved : bid ? t.badges.bid : deal.at_target ? t.badges.atTarget : deal.good_deal ? t.badges.goodDeal : deal.saved_at_ms ? t.badges.saved : t.badges.candidate;
  // A bid listing's amount is where bidding starts: "Bieden vanaf € 0" says nothing.
  const price = p.price_cents !== null && p.price_type === 'FIXED' ? euro(p.price_cents) : p.price_type === 'MIN_BID' && p.price_cents ? t.bidsFrom(euro(p.price_cents)) : bid ? t.bid.price : t.priceUnclear;
  const bidFlags = bid ? [bid.low_start && t.bid.lowStart, bid.new && t.bid.justListed, bid.bids === 0 ? t.bid.noBids : bid.bids !== null && bid.highest_cents !== null && t.bid.highest(euro(bid.highest_cents), bid.bids)].filter(Boolean) : [];
  const comparison = !deal.facts.eligible ? t.notIncluded : bid ? (bid.fixed_median_cents !== null ? t.bid.usualFixed(euro(bid.fixed_median_cents)) : t.bid.noComparison) : deal.median_cents !== null ? t.comparison(deal.below_median_percent, euro(deal.median_cents), deal.comparable_count) : t.noComparison;
  return <li className={'deal-row' + (deal.scam ? ' has-risk' : '') + (bid ? ' is-bid' : '')}>
    <div className="deal-price"><strong>{price}</strong><span>{p.price_type === 'FIXED' ? t.askingPrice : t.noFixedPrice}</span></div>
    <div className="deal-info">
      <div className="deal-title"><h4><ListingLink deal={deal} /></h4><span className={'badge' + (deal.scam?.level === 'likely' || !deal.facts.eligible ? ' blocked' : bid && !deal.stale && !p.reserved ? ' bid' : deal.at_target && !deal.stale ? ' running' : '')}>{badge}</span></div>
      {bidFlags.length > 0 && <p className="deal-bid">{bidFlags.join(' · ')}</p>}
      <p className="deal-spec">{[deal.facts.model, deal.facts.edition !== 'Not specified' && deal.facts.edition, deal.facts.storage !== 'Not specified' && deal.facts.storage, p.city].filter(Boolean).join(' · ')}</p>
      {deal.facts.condition && deal.facts.condition !== 'Not specified' && <p className="deal-extras">{deal.facts.condition}</p>}
      {deal.facts.eligible && deal.facts.extras.length > 0 && <p className="deal-extras">{t.sellerMentions}{deal.facts.extras.map(extra => extra.replace(/ mentioned$/, '')).join(' · ')}</p>}
      <p className="deal-comparison">{comparison}</p>
      {deal.scam && <RiskCard key={scamKey(deal.scam)} scam={deal.scam} deal={deal} />}
      {deal.facts.warnings.length > 0 && <ul className="deal-warnings">{deal.facts.warnings.map(warning => <li key={warning}>{warning}</li>)}</ul>}
      <p className="deal-seen">{t.lastSeen(time(deal.last_seen_ms), deal.best_price_cents !== null && p.price_cents !== null && deal.best_price_cents < p.price_cents ? euro(deal.best_price_cents) : undefined)}</p>
      {deal.saved_at_ms > 0 && <p className="deal-seen">{t.savedAt(t.savedReasons[deal.saved_reason] ?? deal.saved_reason, time(deal.saved_at_ms))}</p>}
    </div>
  </li>;
}

export function Deals({ api, watchID, revision, lastSuccess, dirty, online, view = 'saved' }: { api: API; watchID: string; revision: number; lastSuccess: number; dirty: boolean; online: boolean; view?: 'saved' | 'all' }) {
  const t = useT().deals;
  const [filter, setFilter] = useState<string>(view);
  const [offset, setOffset] = useState(0);
  const [retry, setRetry] = useState(0);
  const [result, setResult] = useState<{ key: string; data: DealsView } | null>(null);
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(true);
  const [hideScams, setHideScams] = useState(() => readFlag(hideScamsKey));
  const key = `${watchPath(watchID)}/deals?view=${filter}&offset=${offset}`;
  useEffect(() => {
    let active = true;
    setLoading(true); setError('');
    api<DealsView>(key).then(data => { if (active) setResult({ key, data }); })
      .catch(() => { if (active) setError(t.loadFailed); })
      .finally(() => { if (active) setLoading(false); });
    return () => { active = false; };
  }, [api, key, revision, lastSuccess, retry, online]);
  const data = result?.key === key ? result.data : null;
  const items = data?.items.filter(deal => !hideScams || deal.scam?.level !== 'likely') ?? [];
  const hidden = (data?.items.length ?? 0) - items.length;
  return <section aria-labelledby="deals-heading" className="deals">
    <div className="section-heading"><h3 id="deals-heading">{t.heading}</h3><p>{t.order}</p></div>
    <p className="deal-note">{t.note}</p>
    {dirty && <p className="notice">{t.dirty}</p>}
    <div className="deals-toolbar"><div className="field"><label htmlFor="deal-view">{t.show}</label><select id="deal-view" value={filter} onChange={event => { setFilter(event.target.value); setOffset(0); }}>
      <option value="saved">{t.views.saved}</option><option value="all">{t.views.all}</option><option value="review">{t.views.review}</option>
    </select></div><label className="check-field"><input type="checkbox" checked={hideScams} onChange={event => { setHideScams(event.target.checked); writeFlag(hideScamsKey, event.target.checked); }} /> {t.hideScams}</label><button type="button" className="secondary" disabled={loading || !online} onClick={() => setRetry(value => value + 1)}>{t.refresh}</button></div>
    {error && <p role="alert" className="runtime-error">{error}{data ? t.earlierBelow : ''}</p>}
    <div aria-busy={loading}>
      {loading && !data && <p role="status" className="empty-note">{t.loading}</p>}
      {data && <>
        <p className="deal-count" role="status">{t.count(data.total, filter, data.review, data.bids)}</p>
        {data.truncated && <p className="notice">{t.truncated}</p>}
        {!data.items.length && <p className="empty-note">{filter === 'saved' ? t.empty.saved : filter === 'review' ? t.empty.review : t.empty.all}</p>}
        {hidden > 0 && <p className="deal-note" role="status">{t.hidden(hidden)}</p>}
        <ul className="deal-list">{items.map(deal => <DealRow key={deal.product.id} deal={deal} />)}</ul>
        {(offset > 0 || data.has_more) && <div className="deal-pages"><button type="button" className="secondary" disabled={loading || offset === 0} onClick={() => setOffset(value => Math.max(0, value - 30))}>{t.previous}</button><span>{data.items.length ? t.range(offset + 1, offset + data.items.length, data.total) : t.noneOnPage}</span><button type="button" className="secondary" disabled={loading || !data.has_more} onClick={() => setOffset(value => value + 30)}>{t.next}</button></div>}
      </>}
    </div>
  </section>;
}
