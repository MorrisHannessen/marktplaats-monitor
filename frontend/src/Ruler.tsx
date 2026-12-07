import { useEffect, useRef, useState, type KeyboardEvent, type PointerEvent, type RefObject } from 'react';
import { PeekingEyes } from './Lookout';
import { useFormat } from './i18n/format';

// A stretch of the ruler with a label, such as the good-deal range. kind picks
// the hatching: an offer is blue-grey, a good deal orange, a fair price green.
export interface RulerZone { from: number; to: number; label: string; kind: 'bid' | 'good' | 'fair' }

// Tags stack at most this high; more at the same price share the top place.
const MAX_LEVEL = 5;
// A touch has to move this far sideways before it drags the eyes, so a swipe
// to scroll the page never moves your max.
const TOUCH_SLOP = 8;

// The market on a ruler (the "Liniaal", .impeccable/mockups/liniaal-schets.html):
// every listing is a small price tag, stacked where prices sit close together;
// the cheapest can be orange and new ones wiggle. With onChange, the Lookout's
// eyes are a slider for a price (your max, or your offer): drag them, tap the
// ruler, or use the arrow keys. All amounts are in cents.
export function Ruler({ prices, value = null, onChange, zones = [], median = null, medianLabel, best = false, fresh = [], old = [], scanning = false, small = false, pill, label, valueText }: {
  prices: number[]; value?: number | null; onChange?: (cents: number) => void;
  zones?: RulerZone[]; median?: number | null; medianLabel?: (cents: number) => string;
  // old: prices of listings on sale for weeks (Biedkans), drawn dashed.
  best?: boolean; fresh?: number[]; old?: number[]; scanning?: boolean; small?: boolean;
  // The text in the black pill above the eyes, the slider's name, and what a
  // screen reader hears for a value.
  pill?: (cents: number) => string; label?: string; valueText?: (cents: number) => string;
}) {
  const { euro } = useFormat();
  const ruler = useRef<HTMLDivElement>(null);
  const touch = useRef<{ id: number; x: number; y: number; dragging: boolean } | null>(null);
  const width = useWidth(ruler);
  // The scale comes from the market only, never from the value: otherwise a
  // drag past the end would widen the ruler under your finger, again and again.
  const scale = rulerScale([...prices, ...zones.flatMap(z => [z.from, z.to]), ...(median !== null ? [median] : [])]);
  const { low, high, step } = scale;
  const at = (cents: number) => Math.min(100, Math.max(0, ((cents - low) / (high - low)) * 100));
  const snap = (cents: number) => Math.min(high, Math.max(Math.max(low, step), Math.round(cents / step) * step));
  const cheapest = best && prices.length ? Math.min(...prices) : null;

  // Tags within a few percent of each other stack, like the pile on the homepage.
  const stacks = new Map<number, number>();
  const slotWidth = small ? 4.5 : 3.4;
  let bestShown = false;
  // Each old price dashes one tag, not every tag at that price; a new tag is never old.
  const oldLeft = new Map<number, number>();
  for (const cents of old) oldLeft.set(cents, (oldLeft.get(cents) ?? 0) + 1);
  const takeOld = (cents: number) => { const n = oldLeft.get(cents) ?? 0; if (n) oldLeft.set(cents, n - 1); return n > 0; };
  const tags = prices.map((cents, i) => {
    const slot = Math.round(at(cents) / slotWidth);
    const level = stacks.get(slot) ?? 0;
    stacks.set(slot, level + 1);
    const isBest = cents === cheapest && !bestShown;
    if (isBest) bestShown = true;
    const isNew = fresh.includes(cents), isOld = !isNew && (value === null || cents > value) && takeOld(cents);
    const kind = isBest ? 'is-best' : value !== null && cents <= value ? 'is-under' : '';
    return <span key={`${i}-${cents}`} className={['ruler-tag', kind, isOld ? 'is-old' : '', isNew ? 'is-new' : ''].join(' ').replace(/\s+/g, ' ').trim()}
      style={{ left: `${at(cents)}%`, ['--level' as string]: Math.min(level, MAX_LEVEL), ['--i' as string]: Math.min(i, 40) }} />;
  });

  // On a narrow ruler only every other amount is written, so labels never touch.
  const labelled = scale.ticks.filter(tick => tick.big);
  const every = width && labelled.length > 1 && width / (labelled.length - 1) < 46 ? 2 : 1;
  const showLabel = (cents: number) => labelled.findIndex(tick => tick.cents === cents) % every === 0;

  const pick = (clientX: number) => {
    const box = ruler.current?.getBoundingClientRect();
    if (!box || !onChange || box.width === 0) return;
    onChange(snap(low + ((clientX - box.left) / box.width) * (high - low)));
  };
  const capture = (event: PointerEvent<HTMLDivElement>) => {
    try { event.currentTarget.setPointerCapture(event.pointerId); } catch { /* a pointer the browser no longer tracks */ }
  };
  const pointerDown = (event: PointerEvent<HTMLDivElement>) => {
    if (!onChange || event.button !== 0) return;
    const onEyes = !!(event.target as Partial<HTMLElement>).closest?.('.ruler-thumb');
    if (event.pointerType === 'touch' && !onEyes) {
      // Wait: a swipe up or down scrolls the page; only a sideways move or a tap counts.
      touch.current = { id: event.pointerId, x: event.clientX, y: event.clientY, dragging: false };
      return;
    }
    touch.current = { id: event.pointerId, x: event.clientX, y: event.clientY, dragging: true };
    capture(event);
    pick(event.clientX);
  };
  const pointerMove = (event: PointerEvent<HTMLDivElement>) => {
    const press = touch.current;
    if (!press || press.id !== event.pointerId) return;
    if (!press.dragging) {
      const dx = Math.abs(event.clientX - press.x), dy = Math.abs(event.clientY - press.y);
      if (dx < TOUCH_SLOP || dx < dy) return;
      press.dragging = true;
      capture(event);
    }
    pick(event.clientX);
  };
  const pointerUp = (event: PointerEvent<HTMLDivElement>) => {
    const press = touch.current;
    touch.current = null;
    // A tap that didn't scroll or drag puts the eyes where it landed.
    if (press && press.id === event.pointerId && !press.dragging) pick(event.clientX);
  };
  const key = (event: KeyboardEvent) => {
    if (!onChange) return;
    const current = Math.min(high, Math.max(low, value ?? median ?? low));
    const moves: Record<string, number> = { ArrowLeft: -step, ArrowDown: -step, ArrowRight: step, ArrowUp: step, PageDown: -step * 10, PageUp: step * 10 };
    if (event.key in moves) onChange(snap(current + moves[event.key]));
    else if (event.key === 'Home') onChange(snap(low));
    else if (event.key === 'End') onChange(high);
    else return;
    event.preventDefault();
  };

  const position = value !== null ? at(value) : 0;
  return <div ref={ruler} className={['ruler', small ? 'is-small' : '', onChange ? 'is-live' : '', scanning ? 'is-scanning' : ''].join(' ').trim()}
    onPointerDown={pointerDown} onPointerMove={pointerMove} onPointerUp={pointerUp} onPointerCancel={() => { touch.current = null; }}>
    {zones.map(zone => <span key={zone.kind} className={`ruler-zone is-${zone.kind}`} style={{ left: `${at(zone.from)}%`, width: `${at(zone.to) - at(zone.from)}%` }}>{!small && <small>{zone.label}</small>}</span>)}
    {median !== null && !small && <span className={'ruler-median' + (at(median) > 70 ? ' is-right' : '')} style={{ left: `${at(median)}%` }}><small>{medianLabel?.(median)}</small></span>}
    <span className="ruler-base" />
    {scale.ticks.map((tick, i) => <span key={tick.cents} className={'ruler-tick' + (tick.big ? ' is-big' : '') + (i === 0 ? ' is-first' : i === scale.ticks.length - 1 ? ' is-last' : '')} style={{ left: `${at(tick.cents)}%` }}>
      {tick.big && !small && prices.length > 0 && showLabel(tick.cents) && <small>{euro(tick.cents)}</small>}</span>)}
    {tags}
    {value !== null && <span className={'ruler-handle' + (value < low || value > high ? ' is-outside' : '')} style={{ left: `${position}%`, ['--at' as string]: position }}>
      {!small && pill && <span className="ruler-pill" aria-hidden="true">{pill(value)}</span>}
      <PeekingEyes className="ruler-eyes" />
      {onChange && <span className="ruler-thumb" role="slider" tabIndex={0} aria-label={label} aria-valuemin={low / 100} aria-valuemax={high / 100} aria-valuenow={value / 100}
        aria-valuetext={valueText?.(value) ?? euro(value)} onKeyDown={key} />}
    </span>}
    {scanning && <span className="ruler-scan"><PeekingEyes className="ruler-eyes" /></span>}
  </div>;
}

// The ruler's width in pixels, to decide how many amounts fit under it.
function useWidth(element: RefObject<HTMLElement | null>) {
  const [width, setWidth] = useState(0);
  useEffect(() => {
    const node = element.current;
    if (!node || typeof ResizeObserver !== 'function') return;
    const observer = new ResizeObserver(([entry]) => setWidth(entry.contentRect.width));
    observer.observe(node);
    return () => observer.disconnect();
  }, []);
  return width;
}

// The span of the ruler, a little wider than the amounts on it, and its ticks:
// four to seven labelled ones at round amounts, with one between each pair.
// step is what a drag or an arrow key moves: about a sixtieth of the span,
// rounded to a round amount, and never less than a euro.
export function rulerScale(amounts: number[]) {
  const round = [100, 200, 500, 1000, 2000, 5000, 10000, 20000, 50000, 100000, 200000, 500000, 1000000];
  if (!amounts.length) return { low: 0, high: 10000, step: 100, ticks: [] as { cents: number; big: boolean }[] };
  let low = Math.min(...amounts), high = Math.max(...amounts);
  if (high === low) { low = Math.max(0, low - 1000); high += 1000; }
  const pad = (high - low) * .08;
  const unit = round.find(u => (high - low + 2 * pad) / u <= 7) ?? round.at(-1)!;
  low = Math.max(0, Math.floor((low - pad) / unit) * unit);
  high = Math.ceil((high + pad) / unit) * unit;
  const step = round.find(u => u >= (high - low) / 60) ?? unit;
  const ticks: { cents: number; big: boolean }[] = [];
  for (let cents = low; cents <= high; cents += unit / 2) ticks.push({ cents, big: (cents - low) % unit === 0 });
  return { low, high, step, ticks };
}
