import { useEffect, useId, useLayoutEffect, useRef, useState, type CSSProperties, type RefObject } from 'react';
import { Doodle, type DoodleName } from './doodles';
import { useT, type Messages } from './i18n';
import { useFormat, type Format } from './i18n/format';
import type { Deal, ScamCheck } from './types';

// The scam check as a case file. A tab with the listing; the source and
// The AI's conclusion in big serif; what was seen, each reason with the drawn
// sign it is about (doodles.tsx) under a red cross, and what checked out with a
// green tick; the pay warning on red tape; odd details on a sticky note; and the
// score as a rubber stamp. The Lookout's eyes peek over the top edge, its
// fingers on the edge.
//
// With motion the card plays once it is on screen: a rubber stamp comes down on
// the score, a pencil crosses out the reasons and signs the file off, and the
// Lookout reacts (a frown at a scam, one brow up at doubt, a happy blink at a
// normal listing). In the app that is quick and the pencil leaves. On the
// homepage (`demo`) the Lookout first reads the listing line by line, the pencil
// stays and taps, and the card says when it is done, so the next one can come.
// Without motion the card is its end state. With motion it waits, faint and
// unstamped, until it is seen, and drops its play classes once it is done.

type Texts = Messages['deals'];

export function listingURL(value: string) {
  try { const url = new URL(value); return url.protocol === 'https:' && url.hostname === 'www.marktplaats.nl' && !url.username && !url.password ? url.href : undefined; }
  catch { return undefined; }
}
export const scamPercent = (scam: ScamCheck) => scam.percent ?? Math.min(scam.score, 95);
const verifiedList = (items: string[], t: Texts) => items.map(item => t.verifiedNames[item] ?? item).join(', ');
// A rating with one decimal: "4,8" in Dutch, "4.8" in English.
const rating = (value: number, format: Format) => value.toLocaleString(format.locale, { minimumFractionDigits: 1, maximumFractionDigits: 1 });
function sellerSummary({ seller: s }: ScamCheck, t: Texts, format: Format) {
  const years = s.active_years === null ? '' : s.active_years === 0 ? t.underAYear : t.years(s.active_years);
  const reviews = s.reviews === null ? '' : s.reviews === 0 ? t.noReviews : t.reviews(s.reviews, rating(s.rating, format));
  const verified = !s.checked ? '' : s.verified.length ? t.verified(verifiedList(s.verified, t)) : t.notVerified;
  return [s.name, s.business && t.business, years, reviews, verified].filter(Boolean).join(' · ');
}
// What did check out, so a score is never just a list of accusations.
function sellerPasses(scam: ScamCheck, t: Texts, format: Format) {
  const s = scam.seller;
  return [
    s.checked && s.verified.length > 0 && t.verified(verifiedList(s.verified, t)),
    !!s.reviews && s.rating >= 4 && t.reviewsAverage(s.reviews, rating(s.rating, format)),
    s.active_years !== null && s.active_years >= 2 && t.years(s.active_years),
    scam.ai && !scam.ai.ai_written_description && t.notAIWritten,
  ].filter((item): item is string => !!item);
}

// Which of the six drawn signs a reason is about: by the rule's key when the
// rules gave it (internal/scam), else by its words, in Dutch or English. A
// reason that fits none gets a plain cross; so does a rule without a sign.
const ruleSigns: Record<string, DoodleName | null> = {
  same_photo: 'photos', one_photo: 'photos',
  payment_outside: 'link', pay_first: 'link', bank_number: 'link', link: 'link', email: 'link', whatsapp: 'link', phone: 'link', foreign_phone: 'link',
  new_account: 'account', new_account_ship: 'account', no_reviews: 'account', not_verified: 'account', bank_unverified: 'account',
  shipping_only: 'parcel', far_shipping: 'parcel',
  abroad: 'far', outside_nl: 'far', location_hidden: 'far', far_buyer: 'far', far_corner: 'far',
  price_below_40: 'tag', price_below_60: 'tag', pressure: null,
};
const wordSigns: [RegExp, DoodleName][] = [
  [/foto|photo|afbeelding|picture|image/i, 'photos'],
  [/prijs|goedkoop|te mooi|helft|\bprice|cheap|too good|\bhalf\b/i, 'tag'],
  [/(?<!bank ?)account|review|profiel|profile|verifi/i, 'account'],
  [/betaal|betaling|tikkie|link|vooraf|overmak|\bpay|up ?front|\bbank|whats ?app|e-?mail/i, 'link'],
  [/verzend|ophalen|koerier|pakket|ship|pick ?up|courier|parcel/i, 'parcel'],
  [/ver weg|buitenland|grens|rand van|uithoek|locatie|afstand|\bfar (away|from)\b|abroad|border|edge of|corner of|location|distance/i, 'far'],
];
export function signOf(text: string, rule?: string): DoodleName | undefined {
  if (rule && rule in ruleSigns) return ruleSigns[rule] ?? undefined;
  return wordSigns.find(([words]) => words.test(text))?.[1];
}

type Face = 'idle' | 'focus' | 'frown' | 'skeptic' | 'happy' | 'surprised';
// The brows (rotation and lift of the left and the right one) and the lids per face.
const faces: Record<Face, { brows: [number, number][]; lids: number }> = {
  idle: { brows: [[0, 0], [0, 0]], lids: 0 },
  focus: { brows: [[7, 1], [-7, 1]], lids: .14 },
  frown: { brows: [[15, 2.5], [-15, 2.5]], lids: .3 },
  skeptic: { brows: [[-7, -4], [-12, 1.5]], lids: .16 },
  happy: { brows: [[-3, -3], [3, -3]], lids: 0 },
  surprised: { brows: [[-2, -6.5], [2, -6.5]], lids: 0 },
};
const faceOf = (scam: ScamCheck): Face => scam.level === 'likely' ? 'frown' : scam.level === 'possible' ? 'skeptic' : scam.ai ? 'happy' : 'idle';

const reducedMotion = () => typeof window.matchMedia !== 'function' || window.matchMedia('(prefers-reduced-motion: reduce)').matches;
const clamp = (value: number, low: number, high: number) => Math.max(low, Math.min(high, value));
const easeInOut = (p: number) => p < .5 ? 2 * p * p : 1 - (-2 * p + 2) ** 2 / 2;
const easeOut = (p: number) => 1 - (1 - p) ** 3;
const easeSine = (p: number) => (1 - Math.cos(Math.PI * p)) / 2;

// ---- The drawings ----
const EYE_X = [17.5, 46.5];
// The pencil lies along +x from its tip at 0,0, turned to point down and left.
const SPLAT = Array.from({ length: 9 }, (_, i) => { const a = i / 9 * Math.PI * 2 + .3, r = 70 + (i % 3) * 16; return { x: 125 + Math.cos(a) * r, y: 80 + Math.sin(a) * r * .62, r: 1.6 + (i % 4) * .9 }; });
const SIGNATURE = 'M4 31c5-12 10-21 14-19s-5 21-1 21 9-17 13-17-2 15 2 15 8-12 12-12 0 11 4 11 8-9 12-9-1 9 3 9 6-6 10-7 M62 22c3 6 6 10 10 10 6 0 9-16 15-16 4 0 1 14 5 14 5 0 8-6 13-8 M6 39c34-4 74-6 118-11';
// Four fingertips over the edge: x, width and height in a 26 by 14 box.
const FINGERS = [[.6, 5.8, 8], [6.4, 6.4, 10.6], [12.6, 6.4, 10], [18.8, 5.8, 7.4]];

const Cross = ({ big = false }: { big?: boolean }) => <svg className={'risk-x boil' + (big ? ' is-big' : '')} viewBox="0 0 16 16" aria-hidden="true" focusable="false"><path d="M3 3l10 10" /><path d="M13 3L3 13" /></svg>;
const Tick = () => <svg className="risk-v boil" viewBox="0 0 18 18" aria-hidden="true" focusable="false"><path d="M3 9.5l4 4 8-9" /></svg>;
// Two photos tied with red string: the same photo at another seller.
const PhotoPair = () => <svg className="risk-pair boil" viewBox="0 0 34 28" aria-hidden="true" focusable="false">
  <g transform="rotate(-8 8 12)"><path d="M2 5h12v10H2z" /><path d="M3.5 13l3.5-4 2.5 2.5 2-1.8 2 2.3" /></g>
  <g className="accent" transform="rotate(7 26 14)"><path d="M20 8h12v10H20z" /><path d="M21.5 16l3.5-4 2.5 2.5 2-1.8 2 2.3" /></g>
  <path className="string" d="M9 16c4 8 10 8 17 3" />
</svg>;
function Peek({ clip }: { clip: string }) {
  return <span className="risk-peek" aria-hidden="true"><svg viewBox="3 6 58 42" focusable="false">
    <defs>{EYE_X.map((x, i) => <clipPath key={x} id={`${clip}-${i}`}><circle cx={x} cy="33" r="12" /></clipPath>)}</defs>
    {EYE_X.map((x, i) => <g key={x}>
      <circle className="risk-eye" cx={x} cy="33" r="13" />
      <g clipPath={`url(#${clip}-${i})`}>
        <g className="risk-pupil"><circle cx={x} cy="33" r="7.5" /><circle className="risk-glint" cx={x + 2.7} cy="30.3" r="2.4" /></g>
        <rect className="risk-lid" x={x - 14} y="19" width="28" height="0" />
      </g>
      <circle className="risk-eye-line" cx={x} cy="33" r="13" />
    </g>)}
    <path className="risk-brow" d="M9 17.5q8.5-5.5 17-1.5" /><path className="risk-brow" d="M38 16q8.5-4 17 1.5" />
  </svg></span>;
}
const Hand = ({ side }: { side: 'left' | 'right' }) => <svg className={`risk-hand is-${side} boil`} viewBox="0 0 26 14" aria-hidden="true" focusable="false">
  <g transform={side === 'right' ? 'translate(26 0) scale(-1 1)' : undefined}>{FINGERS.map(([x, w, h]) => <path key={x} className="risk-finger" d={`M${x} 14.5V${14 - h + w / 2}a${w / 2} ${w / 2} 0 0 1 ${w} 0V14.5`} />)}</g>
</svg>;
const Pencil = () => <span className="risk-pencil" aria-hidden="true">
  <svg className="risk-pencil-art" viewBox="-4 -60 64 64" focusable="false"><g transform="rotate(-45)">
    <path className="p-body" d="M14-4.5H50V4.5H14z" /><path className="p-shine" d="M16-1.6H48" /><path className="p-wood" d="M5-1.7L14-4.5V4.5L5 1.7z" />
    <path className="p-lead" d="M0 0L5-1.7V1.7z" /><path className="p-band" d="M50-4.5h5v9h-5z" /><path className="p-band-line" d="M52.5-4.5v9" />
    <path className="p-eraser" d="M55-4.5h3.5a3 3 0 0 1 3 3v3a3 3 0 0 1-3 3H55z" />
  </g></svg>
  <svg className="risk-taps" viewBox="-14 -14 28 28" focusable="false"><path d="M-6-3l-5-2M-6 3l-5 2M6-3l5-2M6 3l5 2" /></svg>
</span>;
// The rubber stamp seen from above: a wooden block on its inked rubber, a knob on top.
const Stamper = () => <span className="risk-stamper" aria-hidden="true"><span className="risk-stamper-shadow" />
  <svg viewBox="0 0 200 112" preserveAspectRatio="none" focusable="false">
    <rect className="pad" x="3" y="8" width="196" height="102" rx="13" /><rect className="block" x="2" y="2" width="196" height="102" rx="13" />
    <rect className="bevel" x="13" y="13" width="174" height="80" rx="8" /><ellipse className="neck" cx="100" cy="56" rx="27" ry="25" />
    <ellipse className="knob" cx="100" cy="51" rx="21" ry="19" /><ellipse className="shine" cx="93" cy="44" rx="6.5" ry="5" />
  </svg>
</span>;

// The stamp's ink and the slight tremble of drawn lines are SVG filters, added
// to the page once and shared by every card.
function addFilters() {
  if (document.getElementById('risk-ink')) return;
  const holder = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  holder.setAttribute('class', 'risk-filters');
  holder.setAttribute('aria-hidden', 'true');
  // i18n-ignore-start: SVG filter markup
  const boil = (n: number, seed: number) => `<filter id="risk-boil${n}" x="-20%" y="-20%" width="140%" height="140%"><feTurbulence type="fractalNoise" baseFrequency=".06" numOctaves="1" seed="${seed}" result="n"/><feDisplacementMap in="SourceGraphic" in2="n" scale="1.9" xChannelSelector="R" yChannelSelector="G"/></filter>`;
  holder.innerHTML = '<filter id="risk-ink" x="-10%" y="-10%" width="120%" height="120%"><feTurbulence type="fractalNoise" baseFrequency=".9" numOctaves="2" seed="3" result="n"/><feColorMatrix in="n" type="matrix" values="0 0 0 0 1  0 0 0 0 1  0 0 0 0 1  0 0 0 -1.7 1.75" result="holes"/><feComposite in="SourceGraphic" in2="holes" operator="in" result="inked"/><feTurbulence type="fractalNoise" baseFrequency=".04" numOctaves="1" seed="8" result="w"/><feDisplacementMap in="inked" in2="w" scale="2.2"/></filter>'
    + boil(0, 1) + boil(1, 5) + boil(2, 9);
  // i18n-ignore-end
  document.body.appendChild(holder);
}

// What the homepage's round needs from a card.
export interface Demo {
  // A sign turned up in the card (hit) or a reason is pointed at.
  hop: (sign: DoodleName, hit: boolean) => void;
  // The card has played and rested a while.
  done: () => void;
  // The drawings above the card, to tremble along with it.
  doodles: RefObject<HTMLElement | null>;
  // The rule signals' signs, which hop after the reasons.
  ruleSigns?: DoodleName[];
}

export function RiskCard({ scam, deal, demo }: { scam?: ScamCheck; deal?: Deal; demo?: Demo }) {
  const t = useT().deals, format = useFormat();
  const ref = useRef<HTMLDivElement>(null);
  const clip = 'risk-eyes-' + useId().replace(/[^\w-]/g, '');
  const [still, setStill] = useState(reducedMotion);
  useEffect(() => {
    if (typeof window.matchMedia !== 'function') return;
    const query = window.matchMedia('(prefers-reduced-motion: reduce)'), change = () => setStill(query.matches);
    query.addEventListener('change', change);
    return () => query.removeEventListener('change', change);
  }, []);
  const latest = useRef(demo);
  latest.current = demo;
  const percent = scam ? scamPercent(scam) : 0, ai = scam?.ai, model = ai?.model ?? '';
  const ago = ai && ai.checked_ms > 0 ? format.ago(ai.checked_ms) : '';
  const sourceText = ai ? t.aiSource(model, demo ? t.justNow : ago) : '';
  // Before the first paint, so the end state never flashes before the play.
  useLayoutEffect(() => {
    const root = ref.current;
    if (!root || !scam) return;
    addFilters();
    return play(root, {
      still, demo: !!latest.current, level: scam.level, face: faceOf(scam), callbacks: latest,
      source: latest.current && ai ? { reading: dots => t.aiSource(model, t.reading + '.'.repeat(dots)), done: sourceText } : undefined,
    });
    // The card plays once per mount, and again when motion or the homepage's
    // round switches; a changed check comes with a new key.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [still, !!demo]);
  const heading = useId();
  if (!scam) return null;
  const rules = !ai, flagged = scam.level !== 'none';
  const checked = scam.seller.checked || scam.seller.active_years !== null;
  const odd = ai ? [ai.ai_written_description ? t.aiWritten : '', ...ai.odd_details].filter(Boolean) : [];
  const matches = (scam.photo_matches ?? []).filter(match => listingURL(match.url)).slice(0, 3);
  const fails = (ai ? ai.reasons : scam.reasons).map((text, i) => ({ text, sign: signOf(text, ai ? undefined : scam.rules?.[i]) }));
  const passes = sellerPasses(scam, t, format);
  const p = deal?.product;
  // The server says "Not specified" or "(version unspecified)" for a model it didn't recognise.
  const name = deal?.facts.model && !/not specified|unspecified/i.test(deal.facts.model) ? deal.facts.model : p?.title;
  const tab = deal && p ? [name, p.price_cents !== null && p.price_type === 'FIXED' ? format.euro(p.price_cents) : '', p.city].filter(Boolean) : [];
  const motion = !still;
  const row = (i: number) => ({ '--row': i }) as CSSProperties;
  return <div ref={ref} className={`risk-card ${scam.level}${rules ? ' rules' : ''}`}>
    <Peek clip={clip} />
    <Hand side="left" /><Hand side="right" />
    <div className="risk-file">
      {/* In the app the deal's row already names the listing, just above. */}
      {tab.length > 0 && <p className="risk-tab" aria-hidden={demo ? undefined : true}><b>{tab[0]}</b>{tab.slice(1).map(part => ` · ${part}`).join('')}</p>}
      <div className="risk-grid">
        <div className="risk-stamp-zone">
          <div className="risk-stamp" role="img" aria-label={t.scamChance(percent, t.levels[scam.level].toLowerCase(), rules)}>
            <svg className="risk-splat" viewBox="0 0 250 160" aria-hidden="true" focusable="false">{SPLAT.map(dot => <circle key={dot.x} cx={dot.x.toFixed(1)} cy={dot.y.toFixed(1)} r={dot.r.toFixed(1)} />)}</svg>
            <b>{percent}%</b><span>{rules ? t.stampRules : t.levelsLong[scam.level]}</span><small>{rules ? t.stampRulesNote : t.stampAI(model)}</small>
          </div>
          {motion && <Stamper />}
        </div>
        <div className="risk-main" role="note">
          <p className="risk-source">{ai ? sourceText : t.rulesSource(checked)}</p>
          <p className="risk-summary">{ai?.summary || t.rulesSummary(fails.length, scam.level)}</p>
          {(fails.length > 0 || matches.length > 0 || passes.length > 0) && <>
            <p className="risk-h" id={heading}>{fails.length || matches.length ? t.seenHeading : t.okHeading}</p>
            <ul className="risk-checks" aria-labelledby={heading}>
              {fails.map(({ text, sign }, i) => <li key={i + text} className="fail" data-sign={sign} style={row(i)}><span className="risk-mark">{sign ? <><Doodle name={sign} className="boil" /><Cross /></> : <Cross big />}</span><span className="visually-hidden">{t.failPrefix}</span>{text}</li>)}
              {matches.map((match, i) => <li key={match.item_id} className="fail" data-sign="photos" style={row(fails.length + i)}><span className="risk-mark"><PhotoPair /><Cross /></span><a className="photo-match" href={listingURL(match.url)} target="_blank" rel="noopener noreferrer">{t.samePhoto(match.seller_name)}</a></li>)}
              {passes.map((item, i) => <li key={item} className="pass" style={row(fails.length + matches.length + i)}><span className="risk-mark"><Tick /></span><span className="visually-hidden">{t.passPrefix}</span>{item}</li>)}
            </ul>
          </>}
          {flagged && <p className="risk-tape risk-rv">{t.payWarning}</p>}
          {ai && scam.reasons.length > 0 && <details className="scam-details risk-rv"><summary>{t.ruleSignals(scam.reasons.length)}</summary><ul>{scam.reasons.map(item => <li key={item}>{item}</li>)}</ul></details>}
          <p className="risk-seller risk-rv">{checked ? t.seller(sellerSummary(scam, t, format)) : t.sellerNotChecked}</p>
        </div>
        {odd.length > 0 && <div className="risk-sticky"><b>{t.oddNote}</b><ul>{odd.map(item => <li key={item}>{item}</li>)}</ul></div>}
        <p className="risk-sig" aria-hidden="true"><span>{t.signedOff}</span><svg viewBox="0 0 130 44" className="boil" focusable="false"><path d={SIGNATURE} /></svg></p>
      </div>
    </div>
    {motion && <Pencil />}
  </div>;
}

// ---- The play ----
interface Play {
  still: boolean; demo: boolean; level: ScamCheck['level']; face: Face;
  callbacks: RefObject<Demo | undefined>;
  // The source line while the homepage card reads, and after.
  source?: { reading: (dots: number) => string; done: string };
}
// A pencil job: call something, move to a point, draw a path, or (dur only) wait.
interface Job { call?: () => void; move?: () => [number, number]; draw?: SVGPathElement; dur?: number; start?: () => void; from?: [number, number]; len?: number }

// Where a point on an SVG path is, in the card's own pixels.
function pointOn(path: SVGPathElement, length: number, box: DOMRect): [number, number] {
  const point = path.getPointAtLength(length), matrix = path.getScreenCTM();
  if (!matrix) return [0, 0];
  const at = new DOMPoint(point.x, point.y).matrixTransform(matrix);
  return [at.x - box.left, at.y - box.top];
}

// Runs the card: the eyes, hands, stamp, pencil and sticky note. Returns the
// cleanup, which takes away what it added, so a second run starts clean.
function play(root: HTMLElement, o: Play): () => void {
  const one = <T extends Element>(selector: string) => root.querySelector<T>(selector);
  const all = <T extends Element>(selector: string) => [...root.querySelectorAll<T>(selector)];
  const rows = all<HTMLLIElement>('.risk-checks li'); // i18n-ignore: CSS selectors
  const peek = one<HTMLElement>('.risk-peek'), peekArt = peek?.querySelector('svg') ?? null;
  const pupils = all<SVGGElement>('.risk-pupil'), lids = all<SVGRectElement>('.risk-lid'), brows = all<SVGPathElement>('.risk-brow');
  const hands = all<SVGSVGElement>('.risk-hand'), fingers = hands.map(hand => [...hand.querySelectorAll<SVGPathElement>('.risk-finger')]);
  const pencil = one<HTMLElement>('.risk-pencil'), pencilArt = one<SVGSVGElement>('.risk-pencil-art'), taps = one<SVGSVGElement>('.risk-taps');
  const stamper = one<HTMLElement>('.risk-stamper'), stamperArt = stamper?.querySelector('svg') ?? null, stamperShadow = one<HTMLElement>('.risk-stamper-shadow');
  const source = one<HTMLElement>('.risk-source'), main = one<HTMLElement>('.risk-main'), stamp = one<HTMLElement>('.risk-stamp');
  const sig = one<HTMLElement>('.risk-sig'), sigPath = one<SVGPathElement>('.risk-sig path'), tape = one<HTMLElement>('.risk-tape'), sticky = one<HTMLElement>('.risk-sticky'); // i18n-ignore: CSS selectors
  const inks = all<SVGPathElement>('.risk-x path, .risk-v path, .risk-sig path'); // i18n-ignore: CSS selectors
  const startText = source?.textContent ?? '';
  const READ = o.demo ? 1.8 : .55, pace = o.demo ? 1 : .7;
  const visible = (element: HTMLElement | null) => !!element && element.offsetParent !== null;
  let clock = 0;

  // ---- Eyes: pupils, brows and lids, and how far they peek out ----
  const eyes = { look: null as [number, number] | null, pupil: EYE_X.map(() => [2.5, -2]), face: (o.still ? o.face : 'idle') as Face, lid: 0, blinks: [] as number[],
    brow: EYE_X.map(() => ({ r: 0, vr: 0, y: 0, vy: 0 })), off: o.still ? 0 : 46, vOff: 0, up: o.still, duck: false };
  function drawEyes(dt: number) {
    if (!peek || !peekArt) return;
    const box = peekArt.getBoundingClientRect();
    if (box.width) {
      const k = box.width / 58;
      EYE_X.forEach((x, i) => {
        let dx = 2.5, dy = -2;
        if (eyes.look) {
          const ax = eyes.look[0] - (box.left + (x - 3) * k), ay = eyes.look[1] - (box.top + 27 * k), d = Math.hypot(ax, ay) || 1, reach = Math.min(4.6, d / 30);
          dx = ax / d * reach; dy = ay / d * reach;
        }
        const ease = dt ? Math.min(1, dt * 11) : 1, pupil = eyes.pupil[i];
        pupil[0] += (dx - pupil[0]) * ease; pupil[1] += (dy - pupil[1]) * ease;
        pupils[i]?.setAttribute('transform', `translate(${pupil[0].toFixed(2)} ${pupil[1].toFixed(2)})`);
      });
    }
    const face = faces[eyes.face];
    eyes.brow.forEach((brow, i) => {
      const [r, y] = face.brows[i];
      if (dt) { brow.vr += ((r - brow.r) * 240 - brow.vr * 15) * dt; brow.r += brow.vr * dt; brow.vy += ((y - brow.y) * 240 - brow.vy * 15) * dt; brow.y += brow.vy * dt; }
      else { brow.r = r; brow.y = y; }
      brows[i]?.setAttribute('transform', `translate(0 ${brow.y.toFixed(2)}) rotate(${brow.r.toFixed(2)} ${EYE_X[i]} 15.5)`);
    });
    eyes.blinks = eyes.blinks.filter(at => clock - at < .3);
    const blink = eyes.blinks.reduce((most, at) => { const p = (clock - at) / .22; return p > 0 && p < 1 ? Math.max(most, Math.sin(p * Math.PI)) : most; }, 0);
    eyes.lid += (Math.max(face.lids, blink) - eyes.lid) * (dt ? Math.min(1, dt * 14) : 1);
    lids.forEach(lid => lid.setAttribute('height', (eyes.lid * 28).toFixed(2)));
    // Down behind the card until the play starts; ducked when the pointer comes close.
    const to = !eyes.up ? 46 : eyes.duck ? 38 : 0;
    if (dt) { eyes.vOff += ((to - eyes.off) * 150 - eyes.vOff * 13) * dt; eyes.off += eyes.vOff * dt; } else eyes.off = to;
    peek.style.transform = `translateY(${eyes.off.toFixed(2)}px)`;
  }
  const setFace = (face: Face) => { eyes.face = face; };

  if (o.still) {
    drawEyes(0);
    return () => { peek?.style.removeProperty('transform'); };
  }

  // ---- From here on: motion ----
  let frame = 0, last = 0, born = -1, seen = typeof IntersectionObserver !== 'function', alive = true;
  // Frames run while the card plays. In the app they stop a moment after it
  // is done, and come back for a moment when the pointer moves (the eyes
  // follow it); the homepage's card keeps moving.
  let busyUntil = Infinity, lastBoil = '';
  let pointer: [number, number] | null = null, pushX = 0, hover: HTMLLIElement | null = null, duckUntil = -9;
  let gripAt = -9, drumUntil = -9, nextDrum = Infinity, lastSource = '';
  const timers: { at: number; run: () => void }[] = [];
  const later = (seconds: number, run: () => void) => { timers.push({ at: clock + seconds, run }); };
  const callbacks = () => o.callbacks.current;

  root.classList.add('is-play');
  if (!o.demo) root.classList.add('is-quick');
  hands.forEach(hand => hand.classList.add('is-off'));
  inks.forEach(path => { const length = path.getTotalLength() + 1; path.style.strokeDasharray = `${length} ${length}`; path.style.strokeDashoffset = String(length); });

  // ---- The pencil: a queue of moves and strokes over the marks already in the card ----
  const pen = { x: 0, y: 0, ty: 0, vx: 0, lift: 1, queue: [] as Job[], job: null as Job | null, jobTime: 0, on: false, parked: false, nextTap: -1, tapTime: -1, flash: 0 };
  const showPen = (on: boolean) => { pen.on = on; pencil?.classList.toggle('is-on', on); };
  function penStep(dt: number) {
    if (!pencil || !pencilArt || !taps) return;
    const x0 = pen.x;
    let lift = pen.parked ? 0 : 1;
    for (let guard = 0; !pen.job && pen.queue.length && guard < 40; guard++) {
      const job = pen.queue.shift()!;
      if (job.call) { job.call(); continue; }
      job.start?.(); pen.job = job; pen.jobTime = 0;
      if (job.move) { job.from = [pen.x, pen.y]; if (job.dur === undefined) { const [x, y] = job.move(); job.dur = clamp(Math.hypot(x - pen.x, y - pen.y) / 750, .14, .42); } }
      if (job.draw) job.len = job.draw.getTotalLength();
    }
    const job = pen.job;
    if (job) {
      pen.jobTime += dt;
      const k = clamp(pen.jobTime / (job.dur || .001), 0, 1);
      if (job.move && job.from) { const [x, y] = job.move(), e = easeInOut(k); pen.x = job.from[0] + (x - job.from[0]) * e; pen.y = job.from[1] + (y - job.from[1]) * e; }
      else if (job.draw && job.len !== undefined) {
        const length = job.len * easeSine(k);
        job.draw.style.strokeDashoffset = (job.len + 1 - length).toFixed(2);
        [pen.x, pen.y] = pointOn(job.draw, length, root.getBoundingClientRect());
        lift = 0;
      }
      if (k >= 1) pen.job = null;
    }
    // Parked, it rests on the paper, breathes, and now and then taps twice.
    pen.ty = 0;
    if (pen.parked && !pen.job) {
      if (pen.nextTap < 0) pen.nextTap = clock + 1.2;
      if (pen.tapTime < 0 && clock > pen.nextTap) { pen.tapTime = 0; pen.nextTap = clock + 3.8 + Math.random() * 2.4; }
      if (pen.tapTime >= 0) {
        const before = pen.tapTime / .5; pen.tapTime += dt; const phase = pen.tapTime / .5;
        if ((before < .5 && phase >= .5) || phase >= 1) pen.flash = 1;
        pen.ty = -Math.abs(Math.sin(Math.min(phase, 1) * Math.PI * 2)) * 7; lift = -pen.ty / 7;
        if (phase >= 1) pen.tapTime = -1;
      }
      pen.ty += Math.sin(clock * 1.6) * .8;
    }
    pen.flash = Math.max(0, pen.flash - dt * 4);
    if (dt) pen.vx += ((pen.x - x0) / dt - pen.vx) * Math.min(1, dt * 8);
    pen.lift += (lift - pen.lift) * Math.min(1, dt * 16);
    const angle = clamp(pen.vx * .012, -12, 12) + Math.sin(clock * 2.1) * 1.1;
    pencil.style.transform = `translate(${pen.x.toFixed(1)}px, ${(pen.y + pen.ty).toFixed(1)}px)`;
    pencilArt.style.transform = `translate(${(pen.lift * 2).toFixed(2)}px, ${(-pen.lift * 3).toFixed(2)}px) rotate(${angle.toFixed(2)}deg) scale(${(1 + pen.lift * .06).toFixed(3)})`;
    pencilArt.style.filter = `drop-shadow(${(2 + pen.lift * 5).toFixed(1)}px ${(3 + pen.lift * 6).toFixed(1)}px 2.5px rgb(20 24 32 / ${(.22 - pen.lift * .08).toFixed(3)}))`; // i18n-ignore: a CSS filter
    taps.style.opacity = pen.flash.toFixed(2);
    taps.style.transform = `translateY(${(-pen.ty).toFixed(1)}px)`;
  }

  // ---- The timeline ----
  function verdict() {
    root.classList.add('is-said', 'is-stamped');
    if (source && o.source) source.textContent = o.source.done;
    rows.forEach(row => row.classList.remove('is-reading'));
    // In the app the lines are there at once; only the marks get drawn in.
    if (!o.demo) all('.risk-checks li, .risk-rv').forEach(element => { if (element !== tape) element.classList.add('is-in'); }); // i18n-ignore: CSS selectors
    if (o.level === 'likely') { setFace('surprised'); eyes.vOff -= 250; gripAt = clock; later(.4, () => setFace(o.face)); }
    else { setFace(o.face); if (o.face === 'happy') eyes.blinks.push(clock + .15, clock + .42); }
  }
  function marks() {
    const box = root.getBoundingClientRect();
    pen.x = o.demo ? box.width + 36 : box.width - 30; pen.y = box.height * .42;
    showPen(true); hands[1]?.classList.add('is-off');
    const jobs: Job[] = [];
    for (const row of rows) {
      jobs.push({ call: () => row.classList.add('is-in', 'is-reading') });
      [...row.querySelectorAll<SVGPathElement>('.risk-x path, .risk-v path')].forEach((path, i) => {
        jobs.push({ move: () => pointOn(path, 0, root.getBoundingClientRect()), dur: i ? .08 : undefined });
        jobs.push({ draw: path, dur: (path.closest('.risk-v') ? .2 : .1) * pace });
      });
      jobs.push({ call: () => { row.classList.remove('is-reading'); const sign = row.dataset.sign as DoodleName | undefined; if (sign && o.demo) callbacks()?.hop(sign, true); } }, { dur: .08 * pace });
    }
    if (tape) jobs.push({ call: () => tape.classList.add('is-in') }, { dur: .45 * pace });
    jobs.push({ call: () => {
      all('.risk-rv').forEach(element => element.classList.add('is-in'));
      if (o.demo) (callbacks()?.ruleSigns ?? []).forEach((sign, i) => later(.15 + i * .18, () => callbacks()?.hop(sign, true)));
    } }, { dur: .15 });
    if (sticky && visible(sticky)) jobs.push({ call: () => { sticky.classList.add('is-in'); note.on = true; } }, { dur: .45 * pace });
    if (sig && sigPath && visible(sig)) jobs.push({ call: () => sig.classList.add('is-in') }, { dur: .15 }, { move: () => pointOn(sigPath, 0, root.getBoundingClientRect()) }, { draw: sigPath, dur: .9 * pace });
    // A narrow card hides the signature; it is there, signed, if the card widens.
    else if (sig && sigPath) jobs.push({ call: () => { sig.classList.add('is-in'); sigPath.style.strokeDashoffset = '1'; } });
    if (o.demo) jobs.push({ move: park, dur: .5 }, { call: () => { pen.parked = true; nextDrum = clock + 2.4; finish(); later(3.4, () => callbacks()?.done()); } });
    else jobs.push({ start: () => showPen(false), move: () => [root.offsetWidth - 30, -30], dur: .6 }, { call: () => { hands[1]?.classList.remove('is-off'); if (pencil) pencil.hidden = true; finish(); busyUntil = clock + 1; } });
    pen.queue.push(...jobs);
  }
  // The play is over: what React renders from now on (a changed reason, another
  // language) shows at once, and in the app the drawn lines stop trembling.
  function finish() { root.classList.remove('is-play', 'is-quick'); }
  function park(): [number, number] {
    const box = root.getBoundingClientRect();
    if (sig && sigPath && visible(sig)) { const [x, y] = pointOn(sigPath, sigPath.getTotalLength(), box); return [x + 8, y - 4]; }
    return [box.width - 64, box.height - 22];
  }
  function begin() {
    if (born >= 0) return;
    born = clock;
    later(.25, () => { eyes.up = true; setFace('focus'); });
    later(.4, () => hands.forEach(hand => hand.classList.remove('is-off')));
    later(READ, verdict);
    later(READ + .4, marks);
  }

  // ---- The rubber stamp: hovers while the listing is read, comes down, lifts off ----
  function stamperStep(since: number) {
    if (!stamper || !stamperArt || !stamperShadow || stamper.hidden) return;
    const contact = READ - .13;
    let h = 0, opacity = 1, dx = 0, dy = 0, squash = 1;
    if (since < 0) opacity = 0;
    else if (since < contact) { h = .85 + .06 * Math.sin(clock * 2.4); opacity = clamp(since / .3, 0, 1); dx = Math.sin(clock * 1.7) * 3; }
    else if (since < READ) { const p = (since - contact) / .13; h = .85 * (1 - p * p); dx = Math.sin(clock * 1.7) * 3 * (1 - p); }
    else if (since < READ + .12) squash = .985;
    else if (since < READ + .65) { const p = (since - READ - .12) / .53; h = easeOut(p) * 1.5; opacity = 1 - p; dx = -p * 24; dy = -p * 40; }
    else { stamper.hidden = true; return; }
    stamper.style.opacity = opacity.toFixed(3);
    stamper.style.transform = `translate(${dx.toFixed(1)}px, ${dy.toFixed(1)}px) rotate(-7deg)`;
    stamperArt.style.transform = `translate(${(-h * 6).toFixed(1)}px, ${(-h * 10).toFixed(1)}px) scale(${((1 + .2 * h) * squash).toFixed(3)})`;
    stamperShadow.style.transform = `translate(${(h * 12).toFixed(1)}px, ${(h * 16).toFixed(1)}px)`;
    stamperShadow.style.opacity = (.5 - .22 * h).toFixed(3);
  }

  // ---- The sticky note sways, and flutters when the pointer moves past ----
  const note = { on: false, angle: 0, v: 0, rest: 3, started: false };
  function noteStep(dt: number) {
    if (!note.on || !sticky) return;
    if (!note.started) { note.started = true; note.rest = parseFloat(getComputedStyle(sticky).rotate) || 0; note.angle = note.rest; }
    if (pointer && pushX) {
      const box = sticky.getBoundingClientRect();
      if (pointer[0] > box.left - 80 && pointer[0] < box.right + 80 && pointer[1] > box.top - 60 && pointer[1] < box.bottom + 60) note.v += pushX * 1.6;
    }
    note.v += ((note.rest + Math.sin(clock * 1.45) * 1.2 - note.angle) * 30 - note.v * 2.4) * dt; note.angle += note.v * dt;
    sticky.style.rotate = note.angle.toFixed(2) + 'deg';
  }

  function tick(dt: number) {
    clock += dt;
    for (const timer of timers.filter(item => item.at <= clock)) { timers.splice(timers.indexOf(timer), 1); timer.run(); }
    const since = born < 0 ? -1 : clock - born;
    // The drawn lines tremble while the card plays, and always on the homepage.
    const boil = o.demo || root.classList.contains('is-play') ? String(Math.floor(clock / .12) % 3) : '';
    if (boil !== lastBoil) {
      lastBoil = boil;
      if (boil) root.dataset.boil = boil; else delete root.dataset.boil;
      const doodles = callbacks()?.doodles.current;
      if (doodles) doodles.dataset.boil = boil;
    }
    pushX = clamp(pushX, -40, 40);
    // The homepage card reads first: a highlight goes down the faint lines.
    if (o.demo && since >= 0 && since < READ + .1) {
      const reading = since > .3 && since < READ && rows.length ? Math.floor((since - .3) / .3) % rows.length : -1;
      rows.forEach((row, i) => row.classList.toggle('is-reading', i === reading));
      if (source && o.source && since < READ) { const text = o.source.reading(1 + Math.floor(clock * 3) % 3); if (text !== lastSource) source.textContent = lastSource = text; }
    }
    stamperStep(since);
    noteStep(dt);
    penStep(dt);
    if (o.demo && pen.parked && clock > nextDrum) { drumUntil = clock + .9; nextDrum = clock + 5 + Math.random() * 3; }
    // Fingers drum while it reads and, on the homepage, now and then while it waits.
    const drum = (o.demo && since > .4 && since < READ) || clock < drumUntil, grip = clamp(1 - (clock - gripAt) / .5, 0, 1) * 1.6;
    fingers.forEach((hand, h) => hand.forEach((finger, i) => {
      const up = drum ? Math.max(0, Math.sin(clock * 17 - i * 1.25 - h * .8)) * 2.8 : 0;
      finger.setAttribute('transform', `translate(0 ${(grip - up).toFixed(2)})`);
    }));
    // The eyes follow the pencil while it works, a reason you point at, the
    // lines while it reads, then you, else the stamp.
    if (peek && peekArt) {
      const box = root.getBoundingClientRect();
      let look: [number, number] | null = null;
      if (pen.on && (pen.job || pen.queue.length)) look = [box.left + pen.x, box.top + pen.y + pen.ty];
      else if (hover) { const r = hover.getBoundingClientRect(); look = [r.left + 22, r.top + r.height / 2]; }
      else if (o.demo && since >= 0 && since < READ && main) {
        const step = Math.floor(since / .1), row = rows.find(item => item.classList.contains('is-reading')), r = (row ?? main).getBoundingClientRect();
        look = row ? [r.left + 50 + (step % 3) * (r.width - 80) / 2, r.top + r.height / 2] : [r.left + r.width * (.1 + (step % 4) * .26), r.top + 26];
      }
      else if (pen.tapTime >= 0) look = [box.left + pen.x, box.top + pen.y + pen.ty];
      else if (pointer) look = pointer;
      else if (stamp) { const r = stamp.getBoundingClientRect(); look = [r.left + r.width / 2, r.top + r.height / 2]; }
      eyes.look = look;
      const art = peekArt.getBoundingClientRect(), k = art.width / 58;
      if (pointer && art.width && Math.hypot(pointer[0] - (art.left + 29 * k), pointer[1] - (art.top - eyes.off + 27 * k)) < 50) duckUntil = clock + .8;
      eyes.duck = clock < duckUntil;
      if (since > READ && Math.random() < dt * (o.face === 'happy' ? .45 : .16)) eyes.blinks.push(clock);
      drawEyes(dt);
    }
    pushX = 0;
  }
  function step(now: number) {
    frame = 0;
    const dt = clamp((now - (last || now)) / 1000, 0, .05);
    last = now;
    tick(dt);
    if (alive && seen && !document.hidden && clock < busyUntil) frame = window.requestAnimationFrame(step);
  }
  const wake = () => { if (alive && !frame && seen && !document.hidden) { last = 0; pushX = 0; frame = window.requestAnimationFrame(step); } };

  const moved = (event: PointerEvent) => {
    if (pointer) pushX += event.clientX - pointer[0];
    pointer = [event.clientX, event.clientY];
    if (busyUntil !== Infinity) { busyUntil = clock + 1.5; wake(); }
  };
  const out = (event: PointerEvent) => { if (!event.relatedTarget) pointer = null; };
  const over = (event: PointerEvent) => {
    const row = event.target instanceof Element ? event.target.closest<HTMLLIElement>('.risk-checks li') : null;
    const next = row?.classList.contains('is-in') ? row : null;
    if (next === hover) return;
    hover = next;
    const sign = next?.dataset.sign as DoodleName | undefined;
    if (sign && o.demo) callbacks()?.hop(sign, false);
  };
  document.addEventListener('pointermove', moved, { passive: true });
  document.addEventListener('pointerout', out);
  root.addEventListener('pointerover', over);
  const away = () => { hover = null; };
  root.addEventListener('pointerleave', away);
  document.addEventListener('visibilitychange', wake);
  // It plays once most of it is on screen, and pauses off screen. Without
  // IntersectionObserver (old browsers, tests) it counts as seen.
  const shown = typeof IntersectionObserver === 'function' ? new IntersectionObserver(entries => {
    const entry = entries[entries.length - 1];
    seen = entry.isIntersecting;
    if (entry.intersectionRatio >= .3 || entry.intersectionRect.height >= (entry.rootBounds?.height ?? 800) * .4) begin();
    wake();
  }, { threshold: [0, .05, .1, .2, .3, .6] }) : null;
  if (shown) shown.observe(root); else { begin(); wake(); }
  drawEyes(0);

  return () => {
    alive = false;
    window.cancelAnimationFrame(frame);
    shown?.disconnect();
    document.removeEventListener('pointermove', moved);
    document.removeEventListener('pointerout', out);
    root.removeEventListener('pointerover', over);
    root.removeEventListener('pointerleave', away);
    document.removeEventListener('visibilitychange', wake);
    // Back to the rendered end state, so a second run (StrictMode, reduced
    // motion switched) starts clean.
    root.classList.remove('is-play', 'is-quick', 'is-said', 'is-stamped');
    delete root.dataset.boil;
    const doodles = callbacks()?.doodles.current;
    if (doodles) delete doodles.dataset.boil;
    all('.is-in, .is-reading, .is-off, .is-on').forEach(element => element.classList.remove('is-in', 'is-reading', 'is-off', 'is-on'));
    [...inks, peek, pencil, pencilArt, taps, stamper, stamperArt, stamperShadow, sticky].forEach(element => element?.removeAttribute('style'));
    fingers.flat().forEach(finger => finger.removeAttribute('transform'));
    if (stamper) stamper.hidden = false;
    if (pencil) pencil.hidden = false;
    if (source && o.source) source.textContent = startText;
  };
}
