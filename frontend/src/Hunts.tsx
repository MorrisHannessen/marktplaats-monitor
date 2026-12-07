import { useEffect, useLayoutEffect, useRef, useState, type CSSProperties } from 'react';
import { HuntSymbol, hunts } from './huntSymbols';
import { useT } from './i18n';
import { Eyes } from './Lookout';

// "Waar jaag jij op?": drawn products ride a dashed oval that always turns,
// slowly. The one in front is the pick: its name is the button, and the
// Lookout's eyes peek over the button at it. Drag or swipe to spin it, click a
// product to bring it to the front, or use the arrows (buttons or keys).

const TAU = 2 * Math.PI;
const step = TAU / hunts.length;
// One lap in 48 seconds when nobody touches it.
const DRIFT = TAU / 48;
// Where the pupils rest, from the eye centres, and how far they reach (Lookout.tsx).
const REST = { x: 3.5, y: -2.5 }, REACH = 5;
const clamp = (value: number, low: number, high: number) => Math.max(low, Math.min(high, value));
// An angle as -π…π, so 0 is the spot in front.
const wrap = (angle: number) => ((angle + Math.PI) % TAU + TAU) % TAU - Math.PI;
const reducedMotion = () => typeof window.matchMedia !== 'function' || window.matchMedia('(prefers-reduced-motion: reduce)').matches;

// The oval for a width: size of a product, its middle and radii, where the
// buttons go and how tall it all is. The back row needs room above it, and
// the eyes over the button need room under the product in front.
function geometry(width: number) {
  const size = clamp(width * .095, 56, 112), ry = clamp(width * .08, 54, 96), cy = ry + size * .65 + 12, controls = cy + ry + 40;
  return { size, cx: width / 2, cy, rx: Math.min(width * .42, 480), ry, controls, height: controls + 60 };
}
type Geometry = ReturnType<typeof geometry>;
// A product at angle t: in front it is full size and fully drawn, at the back small and faint.
function spot(t: number, g: Geometry) {
  const depth = (Math.cos(t) + 1) / 2;
  return { x: g.cx + g.rx * Math.sin(t), y: g.cy + g.ry * Math.cos(t), scale: .44 + .56 * depth ** 1.3, opacity: .16 + .84 * depth ** 1.6, z: Math.round(depth * 100) };
}
// The same visual weight for every shape: as wide as it is tall at `size`, then capped.
function box(viewBox: string, size: number) {
  const [, , w, h] = viewBox.split(' ').map(Number), ratio = Math.sqrt(w / h);
  const width = size * ratio, height = size / ratio, fit = Math.min(1, 1.6 * size / width, 1.3 * size / height);
  return { width: width * fit, height: height * fit };
}

// The name on the button rolls up when the product in front changes, and the
// button follows the new name's width.
function Roll({ text }: { text: string }) {
  const [shown, setShown] = useState({ text, before: '', turn: 0 });
  if (shown.text !== text) setShown({ text, before: shown.text, turn: shown.turn + 1 });
  const ref = useRef<HTMLSpanElement>(null);
  useLayoutEffect(() => {
    const roll = ref.current, next = roll?.querySelector<HTMLElement>('.hunt-roll-in');
    if (roll && next) roll.style.width = next.offsetWidth + 'px';
  }, [shown.text]);
  return <span ref={ref} className="hunt-roll" aria-hidden="true">
    {shown.before && <span key={'out' + shown.turn} className="hunt-roll-out">{shown.before}</span>}
    <span key={'in' + shown.turn} className="hunt-roll-in">{shown.text}</span>
  </span>;
}

export function Hunts({ ready, start }: { ready: boolean; start: (prompt: string) => void }) {
  const { landing: t } = useT();
  const names = hunts.map(hunt => t.hunts[hunt.name]);
  const ref = useRef<HTMLDivElement>(null);
  const [front, setFront] = useState(0);
  // Said to screen readers only after they turn it themselves, not while it drifts.
  const [said, setSaid] = useState('');
  const turnRef = useRef<(by: number) => void>(() => {});
  const latest = useRef({ ready, start, names });
  latest.current = { ready, start, names };

  useEffect(() => {
    const root = ref.current;
    if (!root) return;
    const items = [...root.querySelectorAll<HTMLElement>('.hunt-item')];
    const rail = root.querySelector<HTMLElement>('.hunt-rail')!, controls = root.querySelector<HTMLElement>('.hunt-controls')!;
    const eyes = root.querySelector<SVGSVGElement>('.hunt-eyes')!, pupils = eyes.querySelector<SVGGElement>('.lookout-pupils')!;
    const still = reducedMotion(), timers = new Set<number>();
    const later = (run: () => void, ms: number) => { const id = window.setTimeout(() => { timers.delete(id); run(); }, ms); timers.add(id); };
    let g = geometry(root.clientWidth), sizes = items.map(() => ({ width: 0, height: 0 })), centres = items.map(() => ({ x: 0, y: 0 }));
    // angle turns everything: product i stands at angle + i·step. target is
    // where a click or an arrow sends it, vel the spin a drag leaves behind,
    // drift the slow turn of its own.
    let angle = 0, vel = 0, target: number | null = null, drift = 0, holdUntil = 0, frame = 0, last = 0, front = -1;
    let drag: { id: number; startX: number; lastX: number; lastTime: number; vel: number; moving: boolean } | null = null, dragged = false;
    let hovering = false, calm = false, focused = false, onScreen = true, hovered = -1, pointer: { x: number; y: number } | null = null;
    const hold = (ms: number) => { holdUntil = performance.now() + ms; };
    const snap = (a: number) => Math.round(a / step) * step;
    const nearest = (to: number) => to + TAU * Math.round((angle - to) / TAU);

    function layout() {
      g = geometry(root!.clientWidth);
      root!.style.height = g.height + 'px';
      sizes = items.map((item, i) => {
        const size = box(hunts[i].viewBox, g.size);
        item.style.width = size.width + 'px'; item.style.height = size.height + 'px';
        return size;
      });
      Object.assign(rail.style, { left: g.cx - g.rx + 'px', top: g.cy - g.ry + 'px', width: 2 * g.rx + 'px', height: 2 * g.ry + 'px' });
      controls.style.top = g.controls + 'px';
      draw();
    }
    // The pupils look at a point on the page, like the logo's (Lookout.tsx).
    function look(x: number, y: number) {
      const area = eyes.getBoundingClientRect(), view = eyes.viewBox?.baseVal;
      if (!area.width || !view?.width) return;
      const dx = x - (area.left + (32 - view.x) / view.width * area.width), dy = y - (area.top + (33 - view.y) / view.height * area.height);
      const distance = Math.hypot(dx, dy), reach = distance < 4 ? 0 : REACH * Math.min(1, .45 + distance / 400);
      pupils.style.transform = `translate(${((distance ? dx / distance * reach : 0) - REST.x).toFixed(2)}px, ${((distance ? dy / distance * reach : 0) - REST.y).toFixed(2)}px)`;
    }
    function draw() {
      let best = Infinity, first = 0;
      items.forEach((item, i) => {
        const t = wrap(angle + i * step), at = spot(t, g), size = sizes[i];
        // A 2D translate: Safari draws a translate3d above the sticky header,
        // whatever its z-index says.
        item.style.transform = `translate(${(at.x - size.width / 2).toFixed(1)}px, ${(at.y - size.height).toFixed(1)}px) scale(${at.scale.toFixed(3)})`;
        item.style.opacity = at.opacity.toFixed(3);
        item.style.zIndex = String(at.z);
        centres[i] = { x: at.x, y: at.y - size.height * at.scale / 2 };
        if (Math.abs(t) < best) { best = Math.abs(t); first = i; }
      });
      if (first !== front) {
        front = first;
        items.forEach((item, i) => item.classList.toggle('is-front', i === first));
        setFront(first);
      }
      // The dashes of the track travel with the products.
      rail.style.setProperty('--turn', (-angle).toFixed(4) + 'rad');
      if (pointer) look(pointer.x, pointer.y);
      else { const area = root!.getBoundingClientRect(), at = centres[hovered >= 0 ? hovered : front]; look(area.left + at.x, area.top + at.y); }
    }
    const moving = () => !!drag?.moving || target !== null || Math.abs(vel) > .02 || (!still && onScreen && !document.hidden);
    function tick(now: number) {
      frame = 0;
      const dt = last ? Math.min((now - last) / 1000, .05) : 0;
      last = now;
      const busy = !!drag || target !== null || Math.abs(vel) > .02;
      // It slows down under the mouse and stops on a product, on the buttons or with focus inside, so it can be clicked.
      const wanted = still || busy || now < holdUntil || calm || focused ? 0 : hovering ? DRIFT * .3 : DRIFT;
      drift += (wanted - drift) * (1 - Math.exp(-dt * 2.2));
      if (drag?.moving) { /* the pointer turns it */ }
      else if (target !== null) {
        angle += (target - angle) * (still ? 1 : 1 - Math.exp(-dt * 7));
        if (Math.abs(target - angle) < .0006) { angle = target; target = null; }
      } else if (Math.abs(vel) > .02) {
        angle += vel * dt; vel *= Math.exp(-dt * 2.4);
        if (Math.abs(vel) < .5) { vel = 0; target = snap(angle); }
      } else angle -= drift * dt;
      draw();
      if (moving()) frame = window.requestAnimationFrame(tick); else last = 0;
    }
    const wake = () => { if (!frame) { last = 0; frame = window.requestAnimationFrame(tick); } };
    // A turn by hand: one product along, then a pause before it drifts again.
    const turn = (by: number) => {
      target = snap(target ?? angle) - by * step; vel = 0; hold(4500); wake();
      const next = ((front + by) % items.length + items.length) % items.length;
      setSaid(latest.current.names[next]);
    };
    turnRef.current = turn;

    const down = (event: PointerEvent) => {
      if (event.button || (event.target as Element).closest('.hunt-controls')) return;
      dragged = false;
      drag = { id: event.pointerId, startX: event.clientX, lastX: event.clientX, lastTime: event.timeStamp, vel: 0, moving: false };
    };
    const move = (event: PointerEvent) => {
      const under = event.target as Element;
      if (!drag || event.pointerId !== drag.id) {
        calm = event.pointerType === 'mouse' && !!under.closest('.hunt-item, .hunt-controls');
        // Over the button the eyes look at the pointer; anywhere else at the product.
        pointer = event.pointerType === 'mouse' && under.closest('.hunt-go') ? { x: event.clientX, y: event.clientY } : null;
        const item = under.closest<HTMLElement>('.hunt-item');
        hovered = item ? Number(item.dataset.index) : -1;
        if (!frame) draw();
        return;
      }
      if (!drag.moving && Math.abs(event.clientX - drag.startX) > 6) {
        drag.moving = dragged = true; target = null; vel = 0; drift = 0; hovered = -1;
        root.setPointerCapture(event.pointerId); root.classList.add('is-dragging');
      }
      if (!drag.moving) return;
      // The front sits at x = cx + rx·sin(t), so dragging right turns it right.
      const by = (event.clientX - drag.lastX) / g.rx, seconds = Math.max(8, event.timeStamp - drag.lastTime) / 1000;
      angle += by; drag.vel = .6 * drag.vel + .4 * by / seconds;
      drag.lastX = event.clientX; drag.lastTime = event.timeStamp;
      wake();
    };
    const up = (event: PointerEvent) => {
      if (!drag || event.pointerId !== drag.id) return;
      if (drag.moving) {
        root.classList.remove('is-dragging'); hold(3500);
        vel = clamp(drag.vel, -8, 8);
        if (Math.abs(vel) < .5 || still) { vel = 0; target = snap(angle); }
      }
      drag = null; wake();
    };
    const enter = () => { hovering = true; };
    const leave = () => { hovering = calm = false; hovered = -1; pointer = null; if (!frame) draw(); };
    // A click on a product brings it to the front; on the one in front, it goes.
    const click = (event: MouseEvent) => {
      const item = (event.target as Element).closest<HTMLElement>('.hunt-item');
      if (!item || dragged) return;
      const i = Number(item.dataset.index);
      if (i === front && target === null) { if (latest.current.ready) latest.current.start(latest.current.names[i]); return; }
      target = nearest(-i * step); vel = 0; hold(4500); wake();
    };
    const key = (event: KeyboardEvent) => {
      if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return;
      event.preventDefault(); turn(event.key === 'ArrowRight' ? 1 : -1);
    };
    const focusIn = () => { focused = true; };
    const focusOut = (event: FocusEvent) => { if (!root.contains(event.relatedTarget as Node | null)) focused = false; };
    const blink = () => later(() => {
      if (!document.hidden && !still) { eyes.classList.add('is-blinking'); later(() => eyes.classList.remove('is-blinking'), 190); }
      blink();
    }, 2600 + Math.random() * 4400);
    root.addEventListener('pointerdown', down);
    root.addEventListener('pointermove', move);
    root.addEventListener('pointerup', up);
    root.addEventListener('pointercancel', up);
    root.addEventListener('pointerenter', enter);
    root.addEventListener('pointerleave', leave);
    root.addEventListener('click', click);
    root.addEventListener('keydown', key);
    root.addEventListener('focusin', focusIn);
    root.addEventListener('focusout', focusOut);
    document.addEventListener('visibilitychange', wake);
    // Browsers without these (and tests) get the oval still, at its first width.
    const sized = typeof ResizeObserver === 'function' ? new ResizeObserver(layout) : null;
    sized?.observe(root);
    const shown = typeof IntersectionObserver === 'function' ? new IntersectionObserver(entries => { onScreen = entries[entries.length - 1].isIntersecting; if (onScreen) wake(); }) : null;
    shown?.observe(root);
    blink();
    layout(); wake();
    // The first frame places everything without the fade of the front product.
    window.requestAnimationFrame(() => window.requestAnimationFrame(() => root.classList.remove('is-still')));
    return () => {
      window.cancelAnimationFrame(frame); timers.forEach(id => window.clearTimeout(id));
      sized?.disconnect(); shown?.disconnect();
      document.removeEventListener('visibilitychange', wake);
      root.removeEventListener('pointerdown', down);
      root.removeEventListener('pointermove', move);
      root.removeEventListener('pointerup', up);
      root.removeEventListener('pointercancel', up);
      root.removeEventListener('pointerenter', enter);
      root.removeEventListener('pointerleave', leave);
      root.removeEventListener('click', click);
      root.removeEventListener('keydown', key);
      root.removeEventListener('focusin', focusIn);
      root.removeEventListener('focusout', focusOut);
    };
  }, []);

  const name = names[front];
  const chevron = (d: string) => <svg viewBox="0 0 24 24" aria-hidden="true" focusable="false"><path d={d} /></svg>;
  return <div ref={ref} className="hunt-spin is-still" role="group" aria-labelledby="hunts-title">
    <div className="hunt-rail" />
    {/* For the mouse and fingers; keyboards and screen readers use the arrows and the button. */}
    <ul className="hunt-items" aria-hidden="true">{hunts.map((hunt, i) =>
      <li key={hunt.name} className="hunt-item" data-index={i} style={{ '--bob': `${(-i * 1.37 % 3.6).toFixed(2)}s` } as CSSProperties}><HuntSymbol hunt={hunt} /></li>)}
    </ul>
    <div className="hunt-controls">
      <button type="button" className="hunt-step" aria-label={t.huntsPrevious} onClick={() => turnRef.current(-1)}>{chevron('M15 5l-7 7 7 7')}</button>
      <span className={'hunt-go-wrap' + (ready ? '' : ' is-waiting')}>
        <button type="button" className="hunt-go" disabled={!ready} aria-label={t.huntLabel(name)} onClick={() => start(name)}><Roll text={name} /></button>
        <svg className="hunt-eyes lookout" viewBox="3 18 58 28" aria-hidden="true" focusable="false"><Eyes outline /></svg>
      </span>
      <button type="button" className="hunt-step is-next" aria-label={t.huntsNext} onClick={() => turnRef.current(1)}>{chevron('M9 5l7 7-7 7')}</button>
    </div>
    <p className="visually-hidden" aria-live="polite">{said}</p>
  </div>;
}
