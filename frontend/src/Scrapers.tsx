import { useCallback, useEffect, useRef, useState } from 'react';
import { APIError } from './api';
import { useT } from './i18n';
import { useFormat } from './i18n/format';
import type { AdminScraper, AdminScrapersView, AdminSearch, API, Session } from './types';

// Scrapers (admins only, like Gebruikers; .impeccable/mockups/scrapers-schets.html):
// four figures, then one block of places per scraper, filled from the first
// one: a scraper keeps a fixed number of products on time, and the next one
// only starts when the ones before it are full. Under it everything they
// search for: every account's products and the price checks that wait. The
// page asks again every few seconds while it is open; a stopped scraper keeps
// its place and shows why, with Hervat (POST /api/resume, which starts every
// stopped one again).

const seconds = (ms: number, now: number) => Math.max(1, Math.ceil((ms - now) / 1000));

// roleLost: the server says this account is no longer an admin; App asks for
// the session again and leaves the page.
export function Scrapers({ api, online, session, poll = 5000, roleLost }: { api: API; online: boolean; session: Session | null; poll?: number; roleLost?: () => void }) {
  const { scrapers: t } = useT(), format = useFormat();
  const [view, setView] = useState<AdminScrapersView | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [note, setNote] = useState('');
  const [error, setError] = useState('');
  // The countdowns run on the browser's clock between two answers.
  const [now, setNow] = useState(() => Date.now());
  const status = useRef<HTMLDivElement>(null), resumeButton = useRef<HTMLButtonElement>(null);
  // An answer that was asked before one already shown must not replace it,
  // and only the failure of the newest question says the page is old.
  const sequence = useRef(0), applied = useRef(0);
  const load = useCallback(async () => {
    const asked = ++sequence.current;
    try {
      const answer = await api<AdminScrapersView>('/api/admin/scrapers');
      if (asked > applied.current) { applied.current = asked; setView(answer); setLoadError(null); setNow(Date.now()); }
    } catch (failure) {
      if (asked >= sequence.current) throw failure;
    }
  }, [api]);
  // Only a refusal the server words itself says more than "didn't load". The
  // page shows every account's searches, so it empties at once for an
  // account that is no longer an admin.
  const failed = useCallback((failure: unknown) => {
    if (failure instanceof APIError && failure.body.code === 'web.admin_only') { setView(null); roleLost?.(); }
    setLoadError(failure instanceof APIError ? failure.message : '');
  }, [roleLost]);
  // Each new session from App loads again, as on Gebruikers. A hidden tab
  // doesn't ask, and asks at once when it shows again. While an answer is on
  // its way the next question waits, so a slow server still gets through.
  useEffect(() => {
    let current = true, asking = false;
    const ask = () => {
      if (document.hidden || asking) return;
      asking = true;
      load().catch(failure => { if (current) failed(failure); }).finally(() => { asking = false; });
    };
    ask();
    const again = setInterval(ask, poll), ticking = setInterval(() => { if (!document.hidden) setNow(Date.now()); }, 1000);
    document.addEventListener('visibilitychange', ask);
    // An answer to a question from before this moment is dropped.
    return () => { current = false; applied.current = ++sequence.current; clearInterval(again); clearInterval(ticking); document.removeEventListener('visibilitychange', ask); };
  }, [load, failed, session, poll]);
  async function resume() {
    setBusy(true); setNote(''); setError('');
    try {
      await api('/api/resume', 'POST', {});
      setNote(t.resumed);
      // The button goes with the stop reason; the line that says so takes the focus.
      status.current?.focus();
      await load().catch(failed);
    } catch (failure) {
      setError(failure instanceof APIError && failure.message ? failure.message : t.resumeFailed);
    } finally { setBusy(false); }
  }
  // Hervat is off while it works, which takes the focus away; a failure gives it back.
  useEffect(() => { if (error) resumeButton.current?.focus(); }, [error]);
  // The scrapers that run, in the order they get the work: a standby one
  // steps in when the ones before it are full.
  const running = view?.scrapers.filter(scraper => scraper.state !== 'gone') ?? [];
  const stopped = view?.scrapers.filter(scraper => scraper.state === 'stopped') ?? [];
  const share = (scraper: AdminScraper, per: number) => scraper.state === 'standby' || scraper.state === 'stopped' || scraper.state === 'gone'
    ? t.share[scraper.state] : scraper.products >= per ? t.share.full : t.share.part(scraper.products, per);
  const doing = (scraper: AdminScraper, per: number) => {
    switch (scraper.state) {
      case 'searching': return <>{t.doing.searching} <em>{scraper.query}</em></>;
      case 'working': return scraper.next_request_ms > now ? t.doing.next(seconds(scraper.next_request_ms, now)) : t.doing.soon;
      case 'waiting': return <>{t.doing.waiting(new Date(scraper.next_request_ms).toLocaleTimeString(format.locale, { hour: '2-digit', minute: '2-digit' }))}{scraper.reason && <> · {scraper.reason}</>}</>;
      case 'standby': return t.doing.standby(running.indexOf(scraper) * per + 1);
      // Why it stopped is beside Hervat, once.
      case 'stopped': return '';
      default: return scraper.last_seen_ms ? t.doing.gone(format.ago(scraper.last_seen_ms, now)) : '';
    }
  };
  const when = (search: AdminSearch) => {
    if (search.state === 'now') return t.searches.now(search.scraper);
    if (search.state === 'queued') return t.searches.queued;
    if (search.state === 'paused') return t.searches.paused;
    if (search.next_ms <= now) return t.searches.due;
    const left = seconds(search.next_ms, now);
    return left < 60 ? t.searches.inSeconds(left) : t.searches.inMinutes(Math.round(left / 60));
  };
  const minutes = (s: number) => Math.ceil(s / 60);
  const late = !!view && view.check_seconds > view.interval_seconds;
  return <section id="scrapers" className="scrapers" aria-label={t.label} aria-busy={!view && loadError === null}>
    {!view && loadError === null && <p role="status" className="field-note">{t.loading}</p>}
    {!view && loadError !== null && <div className="users-failed">
      <p role="alert">{t.failed}{loadError && <> {loadError}</>}</p>
      <button type="button" className="secondary" onClick={() => { setLoadError(null); load().catch(failed); }}>{t.retry}</button>
    </div>}
    {view && <>
      <div role="status">{loadError !== null && <p className="scrapers-stale">{t.stale}{loadError && <> {loadError}</>}</p>}</div>
      <dl className="overview-stats scraper-stats">
        <div><dt>{t.figures.working}</dt><dd className="overview-stat-value">{view.working} <span>{t.figures.of(view.scrapers.length)}</span></dd></div>
        <div className={view.products > view.capacity ? 'is-late' : undefined}><dt>{t.figures.products}</dt><dd className="overview-stat-value">{view.products} <span>{t.figures.of(view.capacity)}</span></dd></div>
        <div className={late ? 'is-late' : undefined}><dt>{t.figures.every}</dt><dd className="overview-stat-value">{view.check_seconds ? <>{minutes(view.check_seconds)} <span>{t.figures.minutes}</span></> : '–'}</dd></div>
        <div><dt>{t.figures.day}</dt><dd className="overview-stat-value">{view.searches_day < 0 ? '–' : view.searches_day.toLocaleString(format.locale)}</dd></div>
      </dl>
      {view.scrapers.length > 0 && <ul role="list" className="scraper-bar" aria-label={t.bar}>{view.scrapers.map(scraper => <li key={scraper.id} className={`scraper is-${scraper.state}`}>
        <span className="scraper-places" aria-hidden="true">{Array.from({ length: view.per_scraper }, (_, place) =>
          <i key={place} className={place === 0 && scraper.state === 'searching' ? 'is-now' : place < scraper.products ? 'is-on' : undefined} />)}</span>
        <b className="scraper-name">{scraper.id} · {share(scraper, view.per_scraper)}</b>
        <span className="scraper-doing">{doing(scraper, view.per_scraper)}</span>
      </li>)}</ul>}
      {late && <p className="scrapers-late">{t.late(minutes(view.check_seconds), minutes(view.interval_seconds))}</p>}
      {view.working === 0 && <p className="scrapers-late">{t.noneWorking}</p>}
      <div ref={status} role="status" tabIndex={-1}>{note && <p className="users-note">{note}</p>}</div>
      {error && <p role="alert" className="users-error">{error}</p>}
      {stopped.length > 0 && <div className="scrapers-stopped">
        <div><p id="scrapers-stopped-title" className="scrapers-stopped-title">{t.stopped}</p>
          <ul role="list" aria-labelledby="scrapers-stopped-title">{stopped.map(scraper => <li key={scraper.id}><b>{scraper.id}</b> {scraper.reason}</li>)}</ul></div>
        <button ref={resumeButton} type="button" className="primary" disabled={busy || !online} onClick={() => void resume()}>{t.resume}</button>
      </div>}
      <h3 id="scraper-searches-title" className="scrapers-heading">{t.searches.title}</h3>
      {/* The roles are written out: on a narrow page the rows are grids, which makes some browsers forget the table. */}
      {view.searches.length > 0 ? <table role="table" className="scraper-searches" aria-labelledby="scraper-searches-title">
        <thead role="rowgroup"><tr role="row"><th role="columnheader" scope="col">{t.searches.query}</th><th role="columnheader" scope="col">{t.searches.from}</th><th role="columnheader" scope="col">{t.searches.kind}</th><th role="columnheader" scope="col">{t.searches.when}</th></tr></thead>
        <tbody role="rowgroup">{view.searches.map((search, index) => <tr role="row" key={index} className={`is-${search.state}`}>
          <th role="rowheader" scope="row">{search.query}</th>
          <td role="cell" className="search-from">{search.email}</td>
          <td role="cell" className="search-kind">{search.price_check ? t.searches.priceCheck : t.searches.product}</td>
          <td role="cell" className="search-when">{when(search)}</td>
        </tr>)}</tbody>
      </table> : <p className="empty-note">{t.searches.none}</p>}
      {view.more_searches > 0 && <p className="field-note">{t.searches.more(view.more_searches)}</p>}
    </>}
  </section>;
}
