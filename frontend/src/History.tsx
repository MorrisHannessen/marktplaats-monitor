import { useEffect, useState } from 'react';
import { useT } from './i18n';
import { useFormat, type Format } from './i18n/format';
import { watchPath, type API, type HistoryEvent, type PriceHistory, type Watch } from './types';

export type Range = 30 | 90;
export const ranges: readonly Range[] = [30, 90];

// The lowest price per day and what changed for one product, read again when a
// check finishes, the settings change or the period does. While the next one
// loads, the last one for the same product stays, so the panel doesn't jump:
// its data, with the period it is for, or its failure.
export function useHistory(api: API, watch: Watch | undefined, range: Range, online: boolean) {
  const key = watch ? `${watch.id}:${watch.revision}:${watch.status.last_success_ms}:${range}` : '';
  const [state, setState] = useState<{ key: string; data?: PriceHistory; error?: boolean }>({ key: '' });
  useEffect(() => {
    if (!watch || !online) return;
    let active = true;
    api<PriceHistory>(`${watchPath(watch.id)}/history?days=${range}`)
      .then(data => { if (active) setState(Array.isArray(data?.days) ? { key, data } : { key, error: true }); })
      .catch(() => { if (active) setState({ key, error: true }); });
    return () => { active = false; };
  }, [api, key, online]);
  const [id, , , days] = state.key.split(':');
  const sameProduct = !!watch && id === watch.id;
  return { data: sameProduct ? state.data : undefined, range: (Number(days) || range) as Range, error: sameProduct && !!state.error, loading: state.key !== key };
}

// A calendar day from the server ("2026-11-02") as a local date.
const dayDate = (day: string) => { const [y, m, d] = day.split('-').map(Number); return new Date(y, m - 1, d); };
export const shortDay = (day: string, format: Format) => dayDate(day).toLocaleDateString(format.locale, { day: 'numeric', month: 'short' });

// One step per day, as a path in a 1000 × 100 box; days without a price leave a gap.
function steps(values: (number | null)[], y: (cents: number) => number) {
  const x = (i: number) => (i / values.length) * 1000;
  let line = '', area = '';
  values.forEach((value, i) => {
    if (value === null) return;
    const previous = i > 0 ? values[i - 1] : null;
    if (previous === null) { line += `M${x(i)} ${y(value)}`; area += `M${x(i)} 100V${y(value)}`; }
    else { line += `V${y(value)}`; area += `V${y(value)}`; }
    line += `H${x(i + 1)}`; area += `H${x(i + 1)}`;
    if (i === values.length - 1 || values[i + 1] === null) area += 'V100Z';
  });
  return { line, area };
}

function Chart({ data, max, range }: { data: PriceHistory; max: number | null; range: Range }) {
  const t = useT().overview.history, format = useFormat();
  const values = data.days.map(day => day.lowest_cents);
  const known = values.filter((value): value is number => value !== null);
  if (!known.length) return <p className="history-none">{t.none}</p>;
  const limit = max !== null ? max * 100 : null;
  const all = limit !== null ? [...known, limit] : known;
  const pad = Math.max((Math.max(...all) - Math.min(...all)) * .18, Math.max(...all) * .03, 100);
  const low = Math.min(...all) - pad, high = Math.max(...all) + pad;
  const y = (cents: number) => Math.round((1 - (cents - low) / (high - low)) * 1000) / 10;
  const { line, area } = steps(values, y);
  const last = values[values.length - 1];
  const lowestAt = data.lowest ? data.days.findIndex(day => day.day === data.lowest!.day) : -1;
  const lowestIsNow = !!data.lowest && last !== null && data.lowest.cents === last && lowestAt === values.length - 1;
  // The max label gives way when it would sit on the price at the end of the line.
  const maxLabel = limit !== null && (last === null || Math.abs(y(limit) - y(last)) > 14);
  const ticks = [0, 1, 2, 3, 4].map(k => data.days[Math.round(k * (data.days.length - 1) / 4)]);
  const name = t.chart(t.ranges[range], data.lowest ? format.euro(data.lowest.cents) : '—', data.now_cents !== null ? format.euro(data.now_cents) : '—');
  return <>
    <div className="history-chart" role="img" aria-label={name}>
      <svg viewBox="0 0 1000 100" preserveAspectRatio="none" aria-hidden="true">
        <path className="history-area" d={area} />
        {limit !== null && <line className="history-max" x1="0" x2="1000" y1={y(limit)} y2={y(limit)} />}
        <path className="history-line" d={line} />
      </svg>
      {maxLabel && <span className="history-tag" style={{ top: `${y(limit!)}%` }} aria-hidden="true">{t.max}</span>}
      {data.lowest && lowestAt >= 0 && !lowestIsNow && <span className="history-dot lowest" style={{ left: `${(lowestAt + .5) / values.length * 100}%`, top: `${y(data.lowest.cents)}%` }} aria-hidden="true" />}
      {last !== null && <><span className="history-dot now" style={{ top: `${y(last)}%` }} aria-hidden="true" /><span className="history-tag now" style={{ top: `${y(last)}%` }} aria-hidden="true">{format.euro(last)}</span></>}
    </div>
    <div className="history-axis" aria-hidden="true">{ticks.map((day, i) => <span key={i}>{shortDay(day.day, format)}</span>)}</div>
  </>;
}

// The lowest price per day, beside what is on sale. The tabs show the period
// chosen; the dashboard's figures name the lowest of the period shown.
export function HistoryPanel({ history, max, range, setRange }: { history: ReturnType<typeof useHistory>; max: number | null; range: Range; setRange: (range: Range) => void }) {
  const t = useT().overview.history;
  const data = history.data, shown = history.range;
  return <section className="history" aria-labelledby="history-title" aria-busy={history.loading}>
    <div className="history-head"><h4 id="history-title">{t.title}</h4>
      <div className="history-ranges" role="group" aria-label={t.range}>{ranges.map(option => <button key={option} type="button" aria-pressed={range === option} onClick={() => setRange(option)}>{t.ranges[option]}</button>)}</div></div>
    {!data ? <p className="history-none">{t.loading}</p> : <>
      <Chart data={data} max={max} range={shown} />
    </>}
  </section>;
}

// When something happened: the time today, "gisteren", or the day.
export function when(ms: number, format: Format, yesterday: string, now = new Date()) {
  const date = new Date(ms), today = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  if (date >= today) return date.toLocaleTimeString(format.locale, { hour: '2-digit', minute: '2-digit' });
  if (date >= new Date(today.getFullYear(), today.getMonth(), today.getDate() - 1)) return yesterday;
  return date.toLocaleDateString(format.locale, { weekday: 'short', day: 'numeric', month: 'short' });
}

export function describe(event: HistoryEvent, t: ReturnType<typeof useT>['overview']['changes'], format: Format) {
  const price = format.euro(event.price_cents), place = [event.title, event.city].filter(Boolean).join(' · ');
  if (event.kind === 'found') return [t.found(price), place];
  if (event.kind === 'price_drop') return [t.priceDrop(price), [event.previous_cents !== null && t.was(format.euro(event.previous_cents)), event.title].filter(Boolean).join(' · ')];
  if (event.kind === 'gone') return [t.gone(price), event.title];
  return [t.scamHidden, `${price} · ${event.title}`];
}

export function Changes({ events }: { events: HistoryEvent[] }) {
  const t = useT().overview.changes, format = useFormat();
  return <section className="changes" aria-labelledby="changes-title">
    <h4 id="changes-title">{t.title}</h4>
    {events.length ? <ul>{events.slice(0, 6).map(event => {
      const [what, detail] = describe(event, t, format);
      return <li key={`${event.kind}:${event.item_id}:${event.at_ms}`}><span className="changes-when">{when(event.at_ms, format, t.yesterday)}</span>
        <span className="changes-what">{what}{detail && <span>{detail}</span>}</span></li>;
    })}</ul> : <p className="changes-none">{t.none}</p>}
  </section>;
}
