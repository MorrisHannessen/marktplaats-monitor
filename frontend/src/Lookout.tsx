import { useEffect, useRef, type AnchorHTMLAttributes, type RefObject } from 'react';

// The Lookout: the logo's two eyes peeking over an orange ledge. These are the
// shapes of assets/icon.svg (scripts/logo/build.py writes that file), drawn
// inline so the eyes can move: the pupils follow the pointer, or the field
// someone is typing in, and the eyes blink every few seconds. Left alone, they
// glance around or scan left and right now and then, so they move on phones
// too. With reduced motion, or `still`, they keep looking up and to the right,
// like the file.

const INK = '#191919';
const ACCENT = '#ef5b24';
// The ink tile behind the eyes and the orange ledge they peek over, in the
// 64-unit grid. The homepage's pile draws its own Lookout from them.
export const TILE = 'M0 46V18C0 5.5 5.5 0 18 0H46C58.5 0 64 5.5 64 18V46Z';
export const LEDGE = 'M0 44H64V46C64 58.5 58.5 64 46 64H18C5.5 64 0 58.5 0 46Z';
// Where the pupils rest, from the eye centres, and how far they can travel.
const REST = { x: 3.5, y: -2.5 };
const REACH = 5;
// The point between the eyes, in the 64-unit grid.
const MIDDLE = { x: 32, y: 33 };

const motionOff = () => typeof window.matchMedia !== 'function' || window.matchMedia('(prefers-reduced-motion: reduce)').matches;
// Fields people type in; sliders, pickers and buttons don't count.
const textTypes = new Set(['', 'text', 'search', 'email', 'url', 'tel', 'password', 'number']);
const isTextField = (target: EventTarget | null): target is HTMLElement => target instanceof HTMLTextAreaElement || (target instanceof HTMLInputElement && textTypes.has(target.type));

// Points the pupils (`.lookout-pupils` inside the svg) at the pointer, or at a
// focused text field, and makes the eyes blink. Without movement for a while
// they go back to rest, and from rest they look around by themselves.
function useWatching(ref: RefObject<SVGSVGElement | null>, active: boolean) {
  useEffect(() => {
    const svg = ref.current;
    const pupils = svg?.querySelector<SVGGElement>('.lookout-pupils');
    if (!svg || !pupils || !active || motionOff()) return;
    let frame = 0, idle = 0, target: { x: number; y: number } | null = null, field: HTMLElement | null = null;
    // Every timer, so unmounting (or StrictMode's second run) stops them all.
    const timers = new Set<number>();
    const later = (run: () => void, ms: number) => { const id = window.setTimeout(() => { timers.delete(id); run(); }, ms); timers.add(id); return id; };
    // The field can be removed or disabled while it has focus, without a focusout.
    const typingIn = () => { if (field && (!field.isConnected || document.activeElement !== field)) field = null; return field; };
    const rest = () => { target = null; pupils.style.transform = ''; };
    // Pupil offset from the eye centres, in grid units.
    const aim = (x: number, y: number) => { pupils.style.transform = `translate(${(x - REST.x).toFixed(2)}px, ${(y - REST.y).toFixed(2)}px)`; };
    const look = () => {
      frame = 0;
      const typing = typingIn();
      const point = typing ? fieldPoint(typing) : target;
      if (!point) return;
      const box = svg.getBoundingClientRect(), view = svg.viewBox?.baseVal;
      if (!box.width || !view?.width) return;
      const dx = point.x - (box.left + (MIDDLE.x - view.x) / view.width * box.width);
      const dy = point.y - (box.top + (MIDDLE.y - view.y) / view.height * box.height);
      const distance = Math.hypot(dx, dy);
      // Close by, they look straight at it; further away, towards it, up to their reach.
      const reach = distance < 4 ? 0 : REACH * Math.min(1, .45 + distance / 400);
      aim(distance ? dx / distance * reach : 0, distance ? dy / distance * reach : 0);
    };
    const schedule = () => { if (!frame) frame = requestAnimationFrame(look); };
    const moved = (event: PointerEvent) => {
      target = { x: event.clientX, y: event.clientY };
      schedule();
      window.clearTimeout(idle); timers.delete(idle);
      idle = later(() => { if (!typingIn()) rest(); }, 2600);
    };
    const left = (event: MouseEvent) => { if (!event.relatedTarget && !typingIn()) rest(); };
    const focused = (event: FocusEvent) => { if (isTextField(event.target)) { field = event.target; schedule(); } };
    // Only leaving the watched field counts, and not when focus goes straight to
    // another field (focusin follows and moves the eyes there without a twitch).
    const blurred = (event: FocusEvent) => {
      if (event.target !== field || isTextField(event.relatedTarget)) return;
      field = null;
      if (target) schedule(); else rest();
    };
    const blinkLater = () => later(() => {
      if (!document.hidden) {
        svg.classList.add('is-blinking');
        later(() => svg.classList.remove('is-blinking'), 190);
      }
      blinkLater();
    }, 2600 + Math.random() * 4400);
    // Left alone: a glance somewhere, or a slow scan left and right (looking
    // for deals), then back to rest.
    const glances: [number, number][] = [[-REACH, 0], [-4, 3], [3, 4], [0, -REACH], [REACH, 1]];
    const idleNow = () => !target && !typingIn() && !document.hidden;
    const wanderLater = () => later(() => {
      if (idleNow()) {
        const steps: [number, number][] = Math.random() < .4 ? [[-REACH, 1], [REACH, 1]] : [glances[Math.floor(Math.random() * glances.length)]];
        steps.forEach(([x, y], index) => later(() => { if (idleNow()) aim(x, y); }, index * 650));
        later(() => { if (idleNow()) rest(); }, steps.length * 650 + 500);
      }
      wanderLater();
    }, 3800 + Math.random() * 4200);
    window.addEventListener('pointermove', moved, { passive: true });
    // Capture, so scrolling inside a panel re-aims too.
    window.addEventListener('scroll', schedule, { passive: true, capture: true });
    // The finale's eyes rise into place; aim again once they're there.
    svg.addEventListener('transitionend', schedule);
    document.addEventListener('mouseout', left);
    document.addEventListener('focusin', focused);
    document.addEventListener('focusout', blurred);
    blinkLater();
    wanderLater();
    return () => {
      cancelAnimationFrame(frame);
      timers.forEach(id => window.clearTimeout(id));
      window.removeEventListener('pointermove', moved);
      window.removeEventListener('scroll', schedule, { capture: true });
      svg.removeEventListener('transitionend', schedule);
      document.removeEventListener('mouseout', left);
      document.removeEventListener('focusin', focused);
      document.removeEventListener('focusout', blurred);
    };
  }, [ref, active]);
}

// Where someone types: the start of the field, not its middle.
function fieldPoint(field: Element) {
  const box = field.getBoundingClientRect();
  return { x: box.left + Math.min(box.width * .3, 160), y: box.top + box.height / 2 };
}

// The two eyes, with the pupils at rest. Also drawn over the button of
// "Waar jaag jij op?" (Hunts.tsx), where they watch the product in front.
export function Eyes({ outline = false }: { outline?: boolean }) {
  const line = outline ? { stroke: INK, strokeWidth: 2.5 } : {};
  return <g className="lookout-eyes">
    <circle cx="17.5" cy="33" r="13" fill="#fff" {...line} />
    <circle cx="46.5" cy="33" r="13" fill="#fff" {...line} />
    <g className="lookout-pupils">
      <circle cx="21" cy="30.5" r="7.5" fill={INK} /><circle cx="50" cy="30.5" r="7.5" fill={INK} />
      <circle cx="23.7" cy="27.8" r="2.4" fill="#fff" /><circle cx="52.7" cy="27.8" r="2.4" fill="#fff" />
    </g>
  </g>;
}

// The mark on its tile. `bleed` fills the square, for round crops such as a
// Telegram avatar.
export function Lookout({ still = false, bleed = false, className = '' }: { still?: boolean; bleed?: boolean; className?: string }) {
  const ref = useRef<SVGSVGElement>(null);
  useWatching(ref, !still);
  return <svg ref={ref} className={('lookout ' + className).trim()} viewBox="0 0 64 64" aria-hidden="true" focusable="false">
    <path d={bleed ? 'M0 0H64V46H0Z' : TILE} fill={INK} />
    <Eyes />
    <path d={bleed ? 'M0 44H64V64H0Z' : LEDGE} fill={ACCENT} />
  </svg>;
}

// The logo: the mark with the name beside it, in the proportions of
// assets/logo.svg. The size comes from --brand-size in the CSS. As a link
// (homepage, sign-up pages) or as the app's page title.
export const Brand = ({ className = '', href = '/', ...link }: AnchorHTMLAttributes<HTMLAnchorElement>) => <a className={('brand ' + className).trim()} href={href} {...link}>
  {/* i18n-ignore: the app's name */}
  <Lookout /><span className="brand-name">Marktplaats Monitor</span>
</a>;
// i18n-ignore: the app's name
export const BrandTitle = () => <h1 className="brand"><Lookout /><span className="brand-name">Marktplaats Monitor</span></h1>;

// Just the eyes, outlined, for peeking over an edge on a light background.
// The svg runs down to y 46; whatever holds it shows only the top part (the
// finale cuts it off at y 39, showing the top of the eyes and all of the pupils).
export function PeekingEyes({ className = '' }: { className?: string }) {
  const ref = useRef<SVGSVGElement>(null);
  useWatching(ref, true);
  return <svg ref={ref} className={('lookout ' + className).trim()} viewBox="3 18 58 28" aria-hidden="true" focusable="false"><Eyes outline /></svg>;
}
