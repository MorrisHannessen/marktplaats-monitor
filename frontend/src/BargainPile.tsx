import { useEffect, useId, useRef, useState } from 'react';
import { useLang, useT } from './i18n';
import { useFormat } from './i18n/format';
import { Eyes, LEDGE, TILE } from './Lookout';
import { explanation, verdict } from './Overview';

// "Koopje of niet?": one product's market as a pile of price tags on a drawn
// price line, with the dashboard's own verdict and sentence above it (the same
// rule and words as Overview.tsx). The Lookout stands on an orange line at your
// max: drag it, or use the arrow keys, and the verdict follows. A check every
// few seconds keeps the market moving: a new listing drops onto its price, a
// sold one floats off on a balloon, a scam gets crossed out and falls through a
// trapdoor in the line, and the Lookout reacts to each. Poke a tag and it jumps.
// With reduced motion the pile stands still; the max still moves.

const SVG = 'http://www.w3.org/2000/svg';
const AXIS = { min: 200, max: 700 }, FACE = 42;
// 23 made-up Mac mini M4 asking prices: the cheapest € 349, 32% under the € 520
// median of the other 22.
const START = [349, 429, 449, 465, 475, 489, 495, 499, 505, 510, 519, 520, 520, 530, 539, 549, 555, 569, 575, 589, 599, 625, 649];
// What the checks do, in turn: mostly new listings, now and then a sale, a
// scam, the cheapest selling and a new cheapest coming in.
const PLAN = ['drop', 'drop', 'scam', 'drop', 'sell', 'sellBest', 'drop', 'drop', 'cheap', 'sell', 'drop', 'scam', 'drop', 'sell'] as const;
const MIN_MAX = 250, MAX_MAX = 680;
// Where the pupils rest, from the eye centres, and how far they reach (Lookout.tsx).
const REST = { x: 3.5, y: -2.5 }, REACH = 5.2;
const clamp = (value: number, low: number, high: number) => Math.max(low, Math.min(high, value));
const reducedMotion = () => typeof window.matchMedia !== 'function' || window.matchMedia('(prefers-reduced-motion: reduce)').matches;
// The median in cents, rounded down as the server does (internal/deals).
const middle = (sorted: number[]) => sorted.length % 2 ? sorted[(sorted.length - 1) / 2] : sorted[sorted.length / 2 - 1] + Math.floor((sorted[sorted.length / 2] - sorted[sorted.length / 2 - 1]) / 2);

function svg<K extends keyof SVGElementTagNameMap>(tag: K, attrs: Record<string, string | number>, parent: Element): SVGElementTagNameMap[K] {
  const node = document.createElementNS(SVG, tag);
  for (const [name, value] of Object.entries(attrs)) node.setAttribute(name, String(value));
  parent.appendChild(node);
  return node;
}

type State = 'fall' | 'rest' | 'float' | 'trap';
interface Tag {
  id: number; price: number; scam: boolean; state: State; counted: boolean; out: boolean; holding: boolean; wait: number;
  x: number; y: number; px: number; ry: number; home: number; jx: number; vy: number;
  rot: number; rest: number; vr: number; sq: number; vsq: number; alpha: number; flipAt: number; hole: number;
  fx: number; fy: number; fvy: number; age: number; at: string; pose: string;
  g: SVGGElement; rg: SVGGElement; body: SVGPathElement; ring: SVGCircleElement; cross?: SVGPathElement; balloon?: SVGGElement;
}
interface Door { x: number; half: number; a: number; va: number; open: boolean; cover: SVGRectElement; left: SVGLineElement; right: SVGLineElement }

export function BargainPile() {
  const lang = useLang();
  const { landing: t, overview: o } = useT();
  const format = useFormat();
  const ref = useRef<HTMLElement>(null);
  const latest = useRef({ t, o, format });
  latest.current = { t, o, format };
  const refresh = useRef(() => {});
  const clip = 'pile-eyes-' + useId().replace(/[^\w-]/g, '');
  // Reduced motion can be switched with the page open: the pile starts over,
  // still or moving, and keeps your max.
  const [still, setStill] = useState(reducedMotion);
  const kept = useRef(400);
  useEffect(() => {
    if (typeof window.matchMedia !== 'function') return;
    const query = window.matchMedia('(prefers-reduced-motion: reduce)'), change = () => setStill(query.matches);
    query.addEventListener('change', change);
    return () => query.removeEventListener('change', change);
  }, []);

  useEffect(() => {
    const root = ref.current;
    if (!root) return;
    const pick = <E extends Element>(selector: string) => root.querySelector<E>(selector)!;
    const chart = pick<SVGSVGElement>('.pile-chart'), verdictBox = pick<HTMLElement>('.pile-verdict'), explain = pick<HTMLElement>('.pile-explain'), live = pick<HTMLElement>('.pile-live');
    const axis = pick<SVGGElement>('.pile-axis'), trap = pick<SVGGElement>('.pile-trap'), pile = pick<SVGGElement>('.pile-tags'), fx = pick<SVGGElement>('.pile-fx'), notes = pick<SVGGElement>('.pile-notes');
    const medianGroup = pick<SVGGElement>('.pile-median'), medianLine = medianGroup.querySelector('line')!, [medianSmall, medianBig] = [...medianGroup.querySelectorAll('text')];
    const bestLabel = pick<SVGTextElement>('.pile-best'), hoverLabel = pick<SVGTextElement>('.pile-hover');
    const handle = pick<SVGGElement>('.pile-max'), maxLine = pick<SVGLineElement>('.pile-max-line'), hit = pick<SVGRectElement>('.pile-max-hit'), ring = pick<SVGRectElement>('.pile-max-ring');
    const lookout = pick<SVGGElement>('.pile-lookout'), face = pick<SVGSVGElement>('.pile-face'), pupils = face.querySelector<SVGGElement>('.lookout-pupils')!;
    const [maxSmall, maxBig] = [...handle.querySelectorAll<SVGTextElement>(':scope > text')];
    const timers = new Set<number>();

    let width = 0, g = { phone: false, pad: 22, tagW: 40, tagH: 20, height: 290, top: 2, base: 256, rise: 18 };
    // The median is in cents, as the dashboard has it.
    let tags: Tag[] = [], doors: Door[] = [], seq = 0, max = kept.current, best: Tag | null = null, median: number | null = null;
    let frame = 0, last = 0, turn = 0, seen = false, started = false, said = '';
    // Everything runs on the drawing's own clock, so it waits while it is off screen.
    let clock = 0, jobs: { at: number; run: () => void }[] = [];
    let look: Tag | null = null, lookUntil = 0, eye = { x: 0, y: 0 }, moodJob: { at: number; run: () => void } | null = null;
    let dizzyUntil = 0, lean = 0, leanV = 0, dragV = 0;
    const later = (ms: number, run: () => void) => { const job = { at: clock + ms / 1000, run }; jobs.push(job); return job; };
    const cancel = (job: { at: number; run: () => void } | null) => { jobs = jobs.filter(j => j !== job); };
    const side = () => Math.random() < .5 ? -1 : 1;
    const between = (low: number, high: number) => low + Math.random() * (high - low);
    const watch = (tag: Tag, seconds: number) => { look = tag; lookUntil = clock + seconds; };

    // ---- The Lookout's moods: wow, sus(picious), sad and dizzy ----
    function mood(name: '' | 'wow' | 'sus' | 'sad' | 'dizzy', ms = 1400) {
      // Dizzy wins until it wears off, so the brows match the spinning eyes.
      if (name !== 'dizzy' && clock < dizzyUntil) return;
      lookout.classList.remove('is-wow', 'is-sus', 'is-sad', 'is-dizzy');
      cancel(moodJob); moodJob = null;
      if (!name) return;
      lookout.classList.add('is-' + name);
      moodJob = later(ms, () => { lookout.classList.remove('is-' + name); moodJob = null; });
    }
    function hop() {
      lookout.classList.remove('is-hopping'); void lookout.getBoundingClientRect(); lookout.classList.add('is-hopping');
      later(700, () => lookout.classList.remove('is-hopping'));
    }

    // ---- Geometry ----
    const xOf = (price: number) => g.pad + (price - AXIS.min) / (AXIS.max - AXIS.min) * (width - 2 * g.pad);
    const priceAt = (x: number) => AXIS.min + (x - g.pad) / (width - 2 * g.pad) * (AXIS.max - AXIS.min);
    const near = (a: Tag, b: Tag) => Math.abs(a.px - b.px) < g.tagW * .8;
    const ground = () => g.base - g.tagH / 2 - 1.5;
    function layout() {
      width = Math.round(chart.getBoundingClientRect().width) || root!.clientWidth || 600;
      const phone = width < 520, tagW = phone ? 28 : 40, tagH = Math.round(tagW / 2), height = phone ? 260 : 290;
      g = { phone, pad: 22, tagW, tagH, height, top: 2, base: height - 34, rise: tagH * .9 };
      chart.setAttribute('viewBox', `0 0 ${width} ${height}`); chart.style.height = height + 'px';
      drawAxis();
      tags.forEach(shape); restack();
      tags.forEach(tag => { if (!tag.out) { tag.x = tag.px; if (tag.state === 'rest') tag.y = tag.ry; } });
      placeLines();
    }
    function drawAxis() {
      axis.replaceChildren();
      // A drawn line: a little uneven, the same every time.
      let d = `M${g.pad - 6} ${g.base}`, seed = 7;
      for (let x = g.pad + 34; x < width - g.pad + 6; x += 34) { seed = (seed * 9301 + 49297) % 233280; d += ` L${x.toFixed(0)} ${(g.base + (seed / 233280 - .5) * 1.4).toFixed(2)}`; }
      svg('path', { class: 'pile-base', d: d + ` L${width - g.pad + 6} ${g.base}` }, axis);
      for (let price = AXIS.min; price <= AXIS.max; price += 100) {
        const x = xOf(price);
        svg('line', { class: 'pile-tick', x1: x, x2: x, y1: g.base + 1, y2: g.base + 7 }, axis);
        svg('text', { class: 'pile-axis-label', x, y: g.base + 27 }, axis).textContent = latest.current.format.euro(price * 100);
      }
    }

    // ---- Tags ----
    function shape(tag: Tag) {
      const w = g.tagW, h = g.tagH, x0 = -w / 2, x1 = w / 2, y0 = -h / 2, y1 = h / 2, notch = h / 2, r = 2.5;
      tag.body.setAttribute('d', `M${x0} 0L${x0 + notch} ${y0}H${x1 - r}Q${x1} ${y0} ${x1} ${y0 + r}V${y1 - r}Q${x1} ${y1} ${x1 - r} ${y1}H${x0 + notch}Z`);
      tag.hole = x0 + notch * 1.05;
      tag.ring.setAttribute('cx', String(tag.hole)); tag.ring.setAttribute('cy', '0'); tag.ring.setAttribute('r', String(h * .13));
      tag.cross?.setAttribute('d', `M${-w * .32} ${-h * .95}L${w * .32} ${h * .95}M${w * .32} ${-h * .95}L${-w * .32} ${h * .95}`);
      tag.home = xOf(tag.price) + tag.jx;
    }
    function add(price: number, scam = false, falling = true, wait = 0): Tag {
      const group = svg('g', { class: 'pile-tag' + (scam ? ' is-scam' : '') }, pile), rg = svg('g', {}, group);
      const tag: Tag = {
        id: ++seq, price, scam, state: falling ? 'fall' : 'rest', counted: !scam && !falling, out: false, holding: false, wait,
        x: 0, y: 0, px: 0, ry: 0, home: 0, jx: between(-2, 2), vy: 0, rot: side() * between(10, 26), rest: between(-6, 6), vr: 0, sq: 1, vsq: 0,
        alpha: falling ? 0 : 1, flipAt: -9, hole: 0, fx: 0, fy: 0, fvy: 0, age: 0, at: '', pose: '',
        g: group, rg, body: svg('path', { class: 'pile-tag-body' }, rg), ring: svg('circle', { class: 'pile-tag-hole' }, rg),
        cross: scam ? svg('path', { class: 'pile-tag-cross', pathLength: 100 }, rg) : undefined,
      };
      group.addEventListener('pointerenter', () => hover(tag));
      group.addEventListener('pointerleave', () => hover(null));
      group.addEventListener('click', () => poke(tag));
      shape(tag); tags.push(tag); restack();
      tag.x = tag.px; tag.y = falling ? g.top + between(10, 40) : tag.ry;
      if (!falling) tag.rot = tag.rest;
      group.style.opacity = String(tag.alpha);
      return tag;
    }
    // Each tag lands on whatever came before it at about the same price, and
    // slides a little to the lower side, so the tags settle into a mound.
    function restack() {
      const placed: Tag[] = [], low = g.pad + g.tagW / 2 - 6, high = width - g.pad - g.tagW / 2 + 6;
      for (const tag of tags.filter(tag => !tag.out || tag.holding).sort((a, b) => a.id - b.id)) {
        let px = tag.home, ry = -Infinity;
        for (const k of [0, -1, 1, -2, 2, -3, 3]) {
          const x = clamp(tag.home + k * g.tagW * .2, low, high);
          let y = ground();
          for (const under of placed) if (Math.abs(under.px - x) < g.tagW * .8) y = Math.min(y, under.ry - g.rise);
          if (y > ry + .5) { ry = y; px = x; }
        }
        tag.px = px; tag.ry = ry; placed.push(tag);
      }
    }
    // Run the mouse over the pile and the tags wobble; the one under it shows its price.
    function hover(tag: Tag | null) {
      tags.forEach(other => other.g.classList.toggle('is-hover', other === tag));
      if (tag && tag.state === 'rest' && !still) { tag.vr += side() * 110; wake(); }
      // Not when still: the clock that would end the look doesn't run then.
      if (tag && !tag.out && !still) watch(tag, .9);
      if (!tag || tag === best || tag.out) { hoverLabel.textContent = ''; return; }
      hoverLabel.textContent = latest.current.format.euro(tag.price * 100);
      hoverLabel.setAttribute('x', String(tag.px)); hoverLabel.setAttribute('y', String(tag.y - g.tagH / 2 - 8));
    }
    // Poke a tag: it jumps, with whatever lies on it.
    function poke(tag: Tag) {
      if (tag.out || tag.state !== 'rest' || still) return;
      tags.filter(other => !other.out && other.state === 'rest' && (other === tag || (near(other, tag) && other.ry < tag.ry)))
        .forEach(other => { other.vy = -between(250, 330); other.vr += side() * between(80, 200); });
      hoverLabel.textContent = '';
      watch(tag, 1.2);
      if (tag === best) { later(120, () => burst(tag.x, tag.y)); mood('wow', 1000); hop(); }
      wake();
    }
    function note(tag: Tag, text: string, danger = false) {
      const left = tag.scam;
      const label = svg('text', { class: 'pile-note' + (danger ? ' is-danger' : ''), x: left ? tag.px - g.tagW / 2 : tag.px, y: tag.y - g.tagH * (left ? 1.1 : .5) - 10, 'text-anchor': left ? 'start' : 'middle' }, notes);
      label.textContent = text;
      later(2300, () => label.remove());
    }
    function burst(x: number, y: number) {
      const group = svg('g', { transform: `translate(${x.toFixed(1)} ${y.toFixed(1)})` }, fx);
      for (let i = 0; i < 8; i++) {
        const arm = svg('g', { transform: `rotate(${(i * 45 + between(-10, 10)).toFixed(0)})` }, group);
        svg('line', { class: 'pile-spark', x1: g.tagW * .45, y1: 0, x2: g.tagW * .45 + between(6, 10), y2: 0, style: `animation-delay:${between(0, 70).toFixed(0)}ms` }, arm);
      }
      later(900, () => group.remove());
    }
    function dust(tag: Tag) {
      const y = g.base - 2, left = tag.x - g.tagW / 2 - 2, right = tag.x + g.tagW / 2 + 2;
      const group = svg('g', { class: 'pile-dust' }, fx);
      svg('path', { class: 'is-left', d: `M${left} ${y}l-6 -2M${left - 1} ${y - 5}l-5 -4` }, group);
      svg('path', { class: 'is-right', d: `M${right} ${y}l6 -2M${right + 1} ${y - 5}l5 -4` }, group);
      later(450, () => group.remove());
    }

    // ---- What the dashboard would say ----
    // Worked out as the server does it (internal/deals): the median and the count
    // are of the other listings, there must be five of them, and the percentage rounds down.
    function update(fresh: boolean, quiet = false) {
      const { o: words, format: f } = latest.current;
      const real = tags.filter(tag => !tag.scam && tag.counted && !tag.out);
      const before = best;
      best = real.reduce<Tag | null>((low, tag) => !low || tag.price < low.price ? tag : low, null);
      const others = real.filter(tag => tag !== best).map(tag => tag.price * 100).sort((a, b) => a - b);
      median = others.length >= 5 ? middle(others) : null;
      for (const tag of tags) if (!tag.scam) { tag.g.classList.toggle('is-under', tag.price <= max); tag.g.classList.toggle('is-best', tag === best); }
      if (best) {
        const price = best.price * 100;
        const pricing = { price_cents: price, median_cents: median, below_median_percent: median ? Math.trunc((median - price) * 100 / median) : 0, comparable_count: others.length };
        const text = verdict(pricing, max, words);
        if (text !== said || quiet) roll(text, quiet);
        explain.textContent = explanation(pricing, max, words, f);
        bestLabel.textContent = f.euro(best.price * 100);
        if (before !== best && fresh) watch(best, 1.6);
      }
      placeLines();
      handle.setAttribute('aria-valuenow', String(max));
      handle.setAttribute('aria-valuetext', `${f.euro(max * 100)}: ${said}`);
    }
    // A new verdict comes in letter by letter.
    function roll(text: string, quiet: boolean) {
      said = text;
      const old = verdictBox.querySelector('.is-in, .is-still'), next = document.createElement('span');
      if (old && !still && !quiet) {
        old.className = 'is-out'; old.setAttribute('aria-hidden', 'true');
        const id = window.setTimeout(() => { timers.delete(id); old.remove(); }, 400);
        timers.add(id);
        next.className = 'is-in';
        // Screen readers get the words whole; the letters are for the eye.
        const heard = document.createElement('span'), drawn = document.createElement('span');
        heard.className = 'visually-hidden'; heard.textContent = text;
        drawn.setAttribute('aria-hidden', 'true');
        let i = 0;
        text.split(' ').forEach((word, w) => {
          if (w) drawn.append(' ');
          const box = document.createElement('span');
          box.className = 'pile-word';
          for (const letter of word) {
            const span = document.createElement('span');
            span.className = 'pile-letter'; span.textContent = letter; span.style.animationDelay = i++ * 24 + 'ms';
            box.append(span);
          }
          drawn.append(box);
        });
        next.append(heard, drawn);
      } else { verdictBox.replaceChildren(); next.className = 'is-still'; next.textContent = text; }
      verdictBox.append(next);
    }
    function placeLines() {
      const { o: words, format: f } = latest.current;
      const mx = xOf(max), right = mx < width - 120, half = FACE / 2;
      maxLine.setAttribute('x1', String(mx)); maxLine.setAttribute('x2', String(mx)); maxLine.setAttribute('y1', String(g.top + FACE + 4)); maxLine.setAttribute('y2', String(g.base + 7));
      Object.entries({ x: mx - 24, y: g.top, width: 48, height: g.base + 8 - g.top }).forEach(([k, v]) => hit.setAttribute(k, String(v)));
      Object.entries({ x: mx - half - 5, y: g.top - 5, width: FACE + 10, height: FACE + 10 }).forEach(([k, v]) => ring.setAttribute(k, String(v)));
      face.setAttribute('x', String(mx - half)); face.setAttribute('y', String(g.top));
      for (const [label, y] of [[maxSmall, g.top + 15], [maxBig, g.top + 36]] as const) {
        label.setAttribute('x', String(right ? mx + half + 8 : mx - half - 8)); label.setAttribute('y', String(y)); label.setAttribute('text-anchor', right ? 'start' : 'end');
      }
      maxSmall.textContent = words.marks.target;
      maxBig.textContent = f.euro(max * 100);
      medianGroup.style.display = median === null ? 'none' : '';
      if (median === null) return;
      const dx = xOf(median / 100);
      // The median's label moves down when the max's label would cover it.
      const clash = right ? dx > mx - 40 && dx < mx + 140 : dx > mx - 140 && dx < mx + 40;
      const y = g.top + (clash ? 62 : 15);
      medianSmall.textContent = words.marks.median;
      medianBig.textContent = f.euro(median);
      for (const [label, ly] of [[medianSmall, y], [medianBig, y + 20]] as const) { label.setAttribute('x', String(dx)); label.setAttribute('y', String(ly)); }
      medianLine.setAttribute('x1', String(dx)); medianLine.setAttribute('x2', String(dx)); medianLine.setAttribute('y1', String(y + 30)); medianLine.setAttribute('y2', String(g.base - 3));
    }

    // ---- Events ----
    function land(tag: Tag) {
      if (tag.scam) {
        watch(tag, 3.6); mood('sus', 3000);
        later(380, () => { tag.g.classList.add('is-flagged'); note(tag, latest.current.t.bargainScam, true); });
        later(1700, () => trapdoor(tag));
        return;
      }
      if (tag.counted) return;
      tag.counted = true;
      const before = best;
      update(true);
      if (!started) return;
      // A new cheapest under your max: the Lookout jumps, and so does the tag.
      if (best === tag && before !== tag && tag.price <= max) {
        mood('wow', 1500); hop(); burst(tag.x, tag.y); watch(tag, 1.8);
        later(160, () => { if (tag.state === 'rest') tag.vy = -340; });
      } else watch(tag, 1.1);
    }
    // Sold: a balloon blows up on the tag and carries it off by its hole.
    function sell(tag: Tag) {
      const wasBest = tag === best;
      note(tag, latest.current.t.bargainSold);
      tag.out = tag.holding = true; tag.state = 'float'; tag.age = 0; tag.vr = 0;
      const r = tag.rot * Math.PI / 180;
      tag.fx = tag.x + tag.hole * Math.cos(r); tag.fy = tag.y + tag.hole * Math.sin(r); tag.fvy = 0;
      tag.balloon = svg('g', { class: 'pile-balloon' }, tag.g);
      const up = svg('g', { class: 'pile-balloon-up' }, tag.balloon);
      svg('path', { class: 'pile-string', d: 'M0 0C-3 -8 3 -16 0 -24' }, up);
      svg('path', { class: 'pile-skin', d: 'M-2.5 -23.5L0 -27.5L2.5 -23.5Z' }, up);
      svg('ellipse', { class: 'pile-skin', cx: 0, cy: -38, rx: 8.5, ry: 10.5 }, up);
      svg('path', { class: 'pile-shine', d: 'M-4.2 -42.5Q-3.8 -45.5 -1.2 -46.5' }, up);
      if (tag.g.classList.contains('is-hover')) hover(null);
      update(true);
      if (wasBest) { mood('sad', 2200); watch(tag, 2.4); } else watch(tag, 1.4);
    }
    // A scam drops through a trapdoor in the price line.
    function trapdoor(tag: Tag) {
      const x = tag.x, half = g.tagW * .75;
      const door: Door = { x, half, a: 0, va: 0, open: true, cover: svg('rect', { class: 'pile-trap-cover', x: x - half, y: g.base - 4, width: half * 2, height: 9 }, trap), left: svg('line', { class: 'pile-flap' }, trap), right: svg('line', { class: 'pile-flap' }, trap) };
      doors.push(door);
      tag.state = 'trap'; tag.out = true; tag.vy = 0; tag.vr = side() * between(120, 260);
      if (tag.g.classList.contains('is-hover')) hover(null);
      watch(tag, 1.2);
      later(650, () => { door.open = false; door.va = -4; });
      // The squint ends by itself (land), so a mood that came after it isn't cut short here.
      later(2000, () => { door.cover.remove(); door.left.remove(); door.right.remove(); doors = doors.filter(d => d !== door); });
    }

    // ---- Motion ----
    const drop = (tag: Tag) => { tag.g.remove(); tags = tags.filter(other => other !== tag); };
    function tick(dt: number) {
      clock += dt;
      // A job cancelled by one that ran before it in this frame stays cancelled.
      for (const job of jobs.filter(job => job.at <= clock)) if (jobs.includes(job)) { cancel(job); job.run(); }
      const h = g.tagH;
      for (const tag of [...tags]) {
        if (tag.wait > 0) { tag.wait -= dt; continue; }
        if (tag.state === 'float') {
          tag.age += dt;
          if (tag.age > .45) {
            // It lifts off; what lay on it drops into the gap.
            if (tag.holding) { tag.holding = false; restack(); }
            tag.fvy = Math.max(tag.fvy - 300 * dt, -125);
            // Hanging from its hole, it swings.
            tag.vr += (-34 * (tag.rot - 90) - 2.2 * tag.vr + Math.sin(tag.age * 2.3 + tag.id) * 40) * dt; tag.rot += tag.vr * dt;
          }
          tag.fx += Math.sin(tag.age * 2.2 + tag.id) * 20 * dt; tag.fy += tag.fvy * dt;
          if (tag.fy < 30) tag.alpha -= dt * 1.1;
          if (tag.alpha <= 0) { drop(tag); continue; }
          tag.balloon?.setAttribute('transform', `rotate(${(Math.sin(tag.age * 2.6 + tag.id) * 8).toFixed(1)})`);
          tag.g.setAttribute('transform', `translate(${tag.fx.toFixed(1)} ${tag.fy.toFixed(1)})`);
          tag.rg.setAttribute('transform', `rotate(${tag.rot.toFixed(1)}) translate(${(-tag.hole).toFixed(1)} 0)`);
          tag.g.style.opacity = String(Math.max(0, tag.alpha));
          continue;
        }
        if (tag.state === 'trap') {
          tag.vy += 2400 * dt; tag.y += tag.vy * dt; tag.rot += tag.vr * dt;
          if (tag.y > g.base + 6) tag.alpha -= dt * 5;
          if (tag.alpha <= 0) { drop(tag); continue; }
        } else {
          tag.x += (tag.px - tag.x) * Math.min(1, dt * 10);
          if (tag.y < tag.ry || tag.vy < 0) {
            tag.vy += 2400 * dt; tag.y += tag.vy * dt;
            if (tag.y >= tag.ry) {
              const impact = tag.vy;
              tag.y = tag.ry;
              if (impact > 220) {
                // It squashes, and what it lands on wobbles.
                tag.sq = clamp(1 - impact / 2400, .6, .95); tag.vsq = 0;
                for (const under of tags) if (under !== tag && !under.out && under.state === 'rest' && near(under, tag) && under.ry > tag.ry && under.ry - tag.ry < g.rise * 1.7) { under.vr += side() * impact * .05; under.vsq -= impact * .004; }
                if (impact > 520 && tag.ry >= ground() - 1) dust(tag);
              }
              if (tag.state === 'fall') { tag.state = 'rest'; land(tag); }
              tag.vy = impact > 170 ? -impact * .22 : 0;
            }
          } else {
            // When the pile shifts under it (a sale, a resize) its spot can end up higher:
            // it slides up instead of jumping there, and a falling tag has landed.
            tag.y += (tag.ry - tag.y) * Math.min(1, dt * 10); tag.vy = 0;
            if (tag.state === 'fall') { tag.state = 'rest'; land(tag); }
          }
          if (tag.state === 'rest') { tag.vr += (-90 * (tag.rot - tag.rest) - 9 * tag.vr) * dt; tag.rot += tag.vr * dt; }
          else tag.rot += (tag.rest - tag.rot) * Math.min(1, dt * 2);
          tag.alpha = Math.min(1, tag.alpha + dt * 7);
        }
        tag.vsq += (-320 * (tag.sq - 1) - 16 * tag.vsq) * dt; tag.sq += tag.vsq * dt;
        // A tag the max passes over flips to its other side.
        const p = (clock - tag.flipAt) / .3, flip = p >= 0 && p < 1 ? Math.max(.08, Math.abs(Math.cos(Math.PI * p))) : 1;
        const at = `translate(${tag.x.toFixed(1)} ${tag.y.toFixed(1)})`, pose = `rotate(${tag.rot.toFixed(1)}) translate(0 ${h / 2}) scale(${((1 + (1 - tag.sq) * .8) * flip).toFixed(3)} ${tag.sq.toFixed(3)}) translate(0 ${-h / 2})`;
        // Only what changed is written, so a settled tag costs no style work.
        if (at !== tag.at) tag.g.setAttribute('transform', tag.at = at);
        if (pose !== tag.pose) tag.rg.setAttribute('transform', tag.pose = pose);
        tag.g.style.opacity = String(Math.max(0, tag.alpha));
      }
      for (const d of doors) {
        if (d.open) d.a += (1.45 - d.a) * Math.min(1, dt * 22);
        else { d.va += (-260 * d.a - 6 * d.va) * dt; d.a += d.va * dt; if (d.a < 0) { d.a = 0; d.va = -d.va * .4; } }
        const c = Math.cos(d.a) * d.half, s = Math.sin(d.a) * d.half;
        Object.entries({ x1: d.x - d.half, y1: g.base, x2: d.x - d.half + c, y2: g.base + s }).forEach(([k, v]) => d.left.setAttribute(k, v.toFixed(1)));
        Object.entries({ x1: d.x + d.half, y1: g.base, x2: d.x + d.half - c, y2: g.base + s }).forEach(([k, v]) => d.right.setAttribute(k, v.toFixed(1)));
      }
      // The cheapest's price rides on top of its part of the pile.
      if (best) {
        const top = Math.min(...tags.filter(tag => !tag.out && (tag === best || near(tag, best!))).map(tag => tag.y));
        bestLabel.setAttribute('x', best.x.toFixed(1)); bestLabel.setAttribute('y', (top - g.tagH / 2 - 9).toFixed(1));
      }
      bestLabel.style.opacity = best && best.state === 'rest' && best.wait <= 0 ? '1' : '0';
      // The Lookout leans when you pull it, and watches what just happened, otherwise the cheapest.
      dragV *= Math.exp(-dt * 8);
      leanV += (-140 * (lean - clamp(-dragV * .03, -22, 22)) - 11 * leanV) * dt; lean += leanV * dt;
      lookout.style.rotate = lean.toFixed(2) + 'deg';
      let ax = 0, ay = 0;
      if (clock < dizzyUntil) { ax = Math.cos(clock * 15); ay = Math.sin(clock * 15); eye = { x: ax, y: ay }; }
      else {
        const target = clock < lookUntil && look && tags.includes(look) ? look : best;
        if (target) {
          const tx = target.state === 'float' ? target.fx : target.x, ty = target.state === 'float' ? target.fy - 30 : target.y;
          const dx = tx - xOf(max), dy = ty - (g.top + FACE * .52), length = Math.hypot(dx, dy) || 1;
          ax = dx / length; ay = dy / length;
        }
        // Still, the eyes are on the cheapest at once.
        const ease = still ? 1 : Math.min(1, dt * 10);
        eye.x += (ax - eye.x) * ease; eye.y += (ay - eye.y) * ease;
      }
      pupils.style.transform = `translate(${(eye.x * REACH - REST.x).toFixed(2)}px, ${(eye.y * REACH - REST.y).toFixed(2)}px)`;
    }
    function step(now: number) {
      frame = 0;
      const dt = clamp((now - (last || now)) / 1000, 0, .05);
      last = now;
      tick(dt);
      if (!still && seen && !document.hidden) frame = window.requestAnimationFrame(step);
    }
    const wake = () => { if (still) { tick(0); return; } if (!frame && seen) { last = 0; frame = window.requestAnimationFrame(step); } };

    // ---- The market keeps moving: a check every few seconds ----
    // New listings follow the spread of the starting market.
    const listing = () => clamp(Math.round((START[1 + Math.floor(Math.random() * (START.length - 1))] + between(-20, 20)) / 5) * 5 - (Math.random() < .35 ? 1 : 0), 415, 690);
    function check() {
      const real = tags.filter(tag => !tag.scam && !tag.out);
      let what: (typeof PLAN)[number] = PLAN[turn++ % PLAN.length];
      if (what === 'drop' && real.length >= 27) what = 'sell';
      if ((what === 'sell' || what === 'sellBest') && real.length <= 19) what = 'drop';
      if (what === 'cheap' && best && best.price <= 389) what = 'drop';
      live.classList.remove('is-ping'); void live.offsetWidth; live.classList.add('is-ping');
      if (what === 'drop') add(listing());
      else if (what === 'cheap') add(Math.round(between(355, 389) / 5) * 5 - 1);
      else if (what === 'scam') add(Math.round(between(190, 245) / 5) * 5, true);
      else if (what === 'sellBest' && best) sell(best);
      else { const pool = real.filter(tag => tag !== best && tag.counted && tag.state === 'rest'); if (pool.length) sell(pool[Math.floor(Math.random() * pool.length)]); }
      later(between(2100, 2900), check);
    }

    // ---- Your max: drag the Lookout, or use the arrow keys ----
    let drag: number | null = null, lastX = 0, lastTime = 0, lastDir = 0, turns: number[] = [];
    function setMax(value: number) {
      const next = clamp(Math.round(value / 10) * 10, MIN_MAX, MAX_MAX);
      if (next === max) return;
      const before = max;
      kept.current = max = next;
      for (const tag of tags) if (!tag.scam && !tag.out && (tag.price <= before) !== (tag.price <= max)) { tag.flipAt = clock; if (tag.state === 'rest' && !still) tag.vy = -130; }
      // Crossing the cheapest: happy one way, sad the other. Not when still: the
      // clock that would end the mood and clear the sparks doesn't run then.
      if (best && !still && (best.price <= before) !== (best.price <= max) && clock >= dizzyUntil) {
        if (best.price <= max) { mood('wow', 1100); hop(); burst(best.x, best.y); } else mood('sad', 1300);
      }
      update(false); wake();
    }
    const down = (event: PointerEvent) => {
      if (event.button) return;
      drag = event.pointerId; lastX = event.clientX; lastTime = event.timeStamp;
      chart.setPointerCapture?.(event.pointerId); root.classList.add('is-dragging');
      event.preventDefault();
    };
    const move = (event: PointerEvent) => {
      if (drag !== event.pointerId) return;
      const area = chart.getBoundingClientRect(), velocity = (event.clientX - lastX) / Math.max(8, event.timeStamp - lastTime) * 1000;
      dragV = velocity; lastX = event.clientX; lastTime = event.timeStamp;
      // Shake it back and forth and it gets dizzy.
      const dir = Math.abs(velocity) > 260 ? Math.sign(velocity) : 0;
      if (dir && lastDir && dir !== lastDir) turns.push(event.timeStamp);
      if (dir) lastDir = dir;
      turns = turns.filter(at => event.timeStamp - at < 1300);
      if (turns.length >= 4 && clock >= dizzyUntil && !still) { turns = []; dizzyUntil = clock + 2.2; mood('dizzy', 2200); }
      if (area.width) setMax(priceAt((event.clientX - area.left) * width / area.width));
      wake();
    };
    const up = (event: PointerEvent) => { if (drag !== event.pointerId) return; drag = null; root.classList.remove('is-dragging'); };
    const key = (event: KeyboardEvent) => {
      const by = event.shiftKey ? 50 : 10;
      if (event.key === 'ArrowLeft' || event.key === 'ArrowDown') setMax(max - by);
      else if (event.key === 'ArrowRight' || event.key === 'ArrowUp') setMax(max + by);
      else if (event.key === 'PageDown') setMax(max - 50);
      else if (event.key === 'PageUp') setMax(max + 50);
      else if (event.key === 'Home') setMax(MIN_MAX);
      else if (event.key === 'End') setMax(MAX_MAX);
      else return;
      event.preventDefault();
    };
    handle.addEventListener('pointerdown', down);
    chart.addEventListener('pointermove', move);
    chart.addEventListener('pointerup', up);
    chart.addEventListener('pointercancel', up);
    chart.addEventListener('lostpointercapture', up);
    handle.addEventListener('keydown', key);
    const blink = () => {
      const id = window.setTimeout(() => {
        timers.delete(id);
        if (!document.hidden && !still && seen) { lookout.classList.add('is-blinking'); const off = window.setTimeout(() => { timers.delete(off); lookout.classList.remove('is-blinking'); }, 190); timers.add(off); }
        blink();
      }, 2400 + Math.random() * 3600);
      timers.add(id);
    };

    // ---- Start: the pile drops in once it is seen, then checks keep coming ----
    layout();
    const order = START.map(price => ({ price, order: Math.random() })).sort((a, b) => a.order - b.order).map(({ price }) => price);
    if (still) { order.forEach(price => add(price, false, false)); update(false); tick(0); }
    else {
      // The verdict is there from the start; the pile builds under it.
      order.forEach((price, i) => { const tag = add(price, false, true, .25 + i * .05); tag.counted = true; });
      update(false);
      blink();
    }
    const begin = () => { if (!started && !still) { started = true; later(2600, check); } };
    const sized = typeof ResizeObserver === 'function' ? new ResizeObserver(() => { const before = width; layout(); if (before !== width) wake(); }) : null;
    sized?.observe(chart);
    // Without IntersectionObserver (old browsers, tests) it counts as seen. When
    // several entries come at once (a fast scroll), the last one is now.
    const shown = typeof IntersectionObserver === 'function' ? new IntersectionObserver(entries => { seen = entries[entries.length - 1].isIntersecting; if (seen) { begin(); wake(); } }) : null;
    if (shown) shown.observe(chart); else { seen = true; begin(); wake(); }
    document.addEventListener('visibilitychange', wake);
    refresh.current = () => { drawAxis(); update(false, true); };
    return () => {
      window.cancelAnimationFrame(frame); seen = false;
      timers.forEach(id => window.clearTimeout(id));
      sized?.disconnect(); shown?.disconnect();
      document.removeEventListener('visibilitychange', wake);
      handle.removeEventListener('pointerdown', down);
      chart.removeEventListener('pointermove', move);
      chart.removeEventListener('pointerup', up);
      chart.removeEventListener('pointercancel', up);
      chart.removeEventListener('lostpointercapture', up);
      handle.removeEventListener('keydown', key);
      refresh.current = () => {};
      // What it drew goes too, so a second run (StrictMode, reduced motion switched) starts clean.
      [pile, fx, notes, trap, verdictBox].forEach(layer => layer.replaceChildren());
      hoverLabel.textContent = '';
      lookout.classList.remove('is-wow', 'is-sus', 'is-sad', 'is-dizzy', 'is-hopping', 'is-blinking');
      root.classList.remove('is-dragging');
    };
  }, [still]);
  // Another language: the same pile, its words and prices in the new one.
  useEffect(() => { refresh.current(); }, [lang]);

  return <figure ref={ref} className="pile">
    <p className="pile-meta"><span className="pile-live" aria-hidden="true" />{t.bargainProduct(format.ago(Date.now()))}</p>
    <p className="pile-verdict" />
    <p className="pile-explain" />
    <svg className="pile-chart" role="group" aria-label={t.bargainChart}>
      <g className="pile-axis" aria-hidden="true" />
      <g className="pile-trap" aria-hidden="true" />
      <g className="pile-median" aria-hidden="true"><line /><text className="pile-small" /><text className="pile-big" /></g>
      <g className="pile-tags" aria-hidden="true" />
      <g className="pile-fx" aria-hidden="true" />
      <text className="pile-best" aria-hidden="true" />
      <text className="pile-hover" aria-hidden="true" />
      <g className="pile-notes" aria-hidden="true" />
      <g className="pile-max" tabIndex={0} role="slider" aria-label={o.marks.target} aria-valuemin={MIN_MAX} aria-valuemax={MAX_MAX} aria-orientation="horizontal">
        <line className="pile-max-line" />
        <rect className="pile-max-hit" />
        <rect className="pile-max-ring" rx={13} />
        {/* The Lookout, with lids and brows for its moods; they hide in the ink until a mood pulls them out. */}
        <g className="pile-lookout"><svg className="pile-face" viewBox="0 0 64 64" width={FACE} height={FACE} aria-hidden="true" focusable="false">
          <defs><clipPath id={clip}><circle cx="17.5" cy="33" r="13" /><circle cx="46.5" cy="33" r="13" /></clipPath></defs>
          <path className="pile-face-tile" d={TILE} />
          <Eyes />
          <g clipPath={`url(#${clip})`}><rect className="pile-lid is-left" x="2" y="-10" width="31" height="30" /><rect className="pile-lid is-right" x="31" y="-10" width="31" height="30" /></g>
          <path className="pile-brow is-left" d="M8 13Q16.5 9.5 25 13" /><path className="pile-brow is-right" d="M39 13Q47.5 9.5 56 13" />
          <path className="pile-face-ledge" d={LEDGE} />
        </svg></g>
        <text className="pile-small" aria-hidden="true" /><text className="pile-big" aria-hidden="true" />
      </g>
    </svg>
  </figure>;
}
