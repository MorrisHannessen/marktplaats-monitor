import { useEffect, useMemo, useRef, useState, type CSSProperties, type RefObject } from 'react';
import { localeOf, useT } from './i18n';
import { useFormat } from './i18n/format';
import { Lookout } from './Lookout';

// Plays a looping demo while its card is on screen: each step waits its own
// delay, and after the last one it starts over. Reduced motion, and browsers
// without IntersectionObserver, get the last step (the end picture) and no timers.
function useSteps(delays: readonly number[]): [RefObject<HTMLDivElement | null>, number] {
  const ref = useRef<HTMLDivElement>(null);
  const [still] = useState(() => typeof window.matchMedia !== 'function' || typeof IntersectionObserver === 'undefined'
    || window.matchMedia('(prefers-reduced-motion: reduce)').matches);
  const [step, setStep] = useState(still ? delays.length - 1 : 0);
  const [seen, setSeen] = useState(false);
  useEffect(() => {
    if (still || !ref.current) return;
    const shown = new IntersectionObserver(([entry]) => setSeen(entry.isIntersecting), { threshold: .3 });
    shown.observe(ref.current);
    return () => shown.disconnect();
  }, [still]);
  useEffect(() => {
    if (still || !seen) return;
    const timer = setTimeout(() => setStep(current => (current + 1) % delays.length), delays[step]);
    return () => clearTimeout(timer);
  }, [still, seen, step, delays]);
  return [ref, step];
}

// One made-up product for all three cards, drawn as a line icon: no real listings, no photos.
const Headphones = () => <svg className="hiw-icon" viewBox="0 0 24 24" aria-hidden="true"><path d="M4 14v-2a8 8 0 0 1 16 0v2" /><rect x="3" y="14" width="4.5" height="7" rx="1.6" /><rect x="16.5" y="14" width="4.5" height="7" rx="1.6" /></svg>;
const Caret = () => <span className="hiw-caret" />;

// 1. The product goes in the first field, the max in the second; then the
// listings on Marktplaats right now, with the max line dropping in among them.
// The product is typed letter by letter, so the steps follow its length in the page's language.
const max = '80';
const market = [38, 45, 52, 58, 64, 72, 79, 86, 92, 99, 105, 112, 118, 126];
function Ask() {
  const t = useT().howItWorks, { euro } = useFormat();
  const product = t.product;
  const askDelays = useMemo(() => [600, 300, ...Array.from(product, () => 85), 350, 110, 110, 500, 160, 1100, 3400], [product]);
  const typedEnd = 1 + product.length, maxStart = typedEnd + 1, maxEnd = maxStart + max.length;
  const [ref, step] = useSteps(askDelays);
  const first = product.slice(0, Math.min(Math.max(step - 1, 0), product.length)), second = max.slice(0, Math.min(Math.max(step - maxStart, 0), max.length));
  const typingFirst = step >= 1 && step <= typedEnd, typingSecond = step >= maxStart && step <= maxEnd;
  const ready = step > maxEnd, shown = step >= maxEnd + 3, under = step >= maxEnd + 4;
  return <div ref={ref} className={'hiw-stage hiw-ask' + (ready ? ' is-ready' : '') + (step === maxEnd + 2 ? ' is-pressed' : '') + (shown ? ' is-shown' : '') + (under ? ' is-under' : '')} aria-hidden="true">
    <div className={'hiw-field' + (typingFirst ? ' is-active' : '')}><svg className="hiw-icon" viewBox="0 0 24 24"><circle cx="11" cy="11" r="6.5" /><path d="M20 20l-4.2-4.2" /></svg>
      <span><small>{t.lookingFor}</small><b>{first}{typingFirst && <Caret />}</b></span></div>
    <div className={'hiw-field' + (typingSecond ? ' is-active' : '')}><svg className="hiw-icon" viewBox="0 0 24 24"><path d="M3 12V4h8l10 10-8 8L3 12z" /><circle cx="7.5" cy="8.5" r="1.2" /></svg>
      <span><small>{t.max}</small><b>{step >= maxStart && t.currency}{second}{typingSecond && <Caret />}</b></span></div>
    <span className="hiw-follow">{t.follow}</span>
    <div className="hiw-market">
      <p><span>{t.onMarktplaats}</span><b>{t.underMax(market.filter(price => price <= Number(max)).length)}</b></p>
      <div className="hiw-dots">{market.map((price, index) => <i key={price} className={price <= Number(max) ? 'is-under' : undefined}
        style={{ left: `${price - 30}%`, bottom: `${6 + (index % 3) * 12}px` }} />)}<span className="hiw-max" style={{ left: `${Number(max) - 30}%` }}><b>{t.maxLine(euro(Number(max) * 100))}</b></span></div>
      <p className="hiw-axis"><span>{euro(3000)}</span><span>{euro(13000)}</span></p>
    </div>
  </div>;
}

// 2. Six listings; the glass checks them one by one and keeps the one that fits.
const listings = [{ price: 95, why: 'expensive' }, { price: 30, why: 'broken' }, { price: 62, why: 'suspicious' }, { price: 110, why: 'expensive' }, { price: 55, why: 'fits' }, { price: 88, why: 'almost' }] as const;
const match = 4, route = [0, 2, 5, match];
const scanDelays = route.flatMap((stop, index) => [index ? 650 : 800, stop === match ? 3200 : 260]);
function Scan() {
  const t = useT().howItWorks, { euro } = useFormat();
  const [ref, step] = useSteps(scanDelays);
  const stop = Math.floor(step / 2), judged = new Set(route.slice(0, stop + (step % 2)));
  const found = judged.has(match), at = route[stop];
  return <div ref={ref} className="hiw-stage hiw-scan" aria-hidden="true">
    <span className="hiw-live"><b>{t.searching}</b> {t.seen(312 + step * 13)}</span>
    <div className="hiw-wall">
      {listings.map((listing, index) => <div key={index} className={'hiw-ad' + (index === match && found ? ' is-match' : judged.has(index) || found ? ' is-skipped' : '')}>
        {(judged.has(index) || found) && <span className="hiw-why">{t.why[listing.why]}</span>}
        <span className="hiw-art"><Headphones /></span><b>{euro(listing.price * 100)}</b><small>{t.product}</small>
      </div>)}
      <svg className="hiw-glass" viewBox="0 0 64 64" style={{ '--x': at % 3, '--y': Math.floor(at / 3) } as CSSProperties}>
        <circle cx="26" cy="26" r="19" /><path className="hiw-glass-handle" d="M40 40l16 16" /><path className="hiw-glass-shine" d="M16 18a12 12 0 0 1 8-6" />
      </svg>
    </div>
  </div>;
}

// 3. A phone: the Telegram notification drops in, a tap opens the message.
const notifyDelays = [900, 1600, 260, 200, 3800];
function Notify() {
  const t = useT().howItWorks, { euro, lang } = useFormat();
  const [ref, step] = useSteps(notifyDelays);
  const now = new Date(), locale = localeOf(lang);
  return <div ref={ref} className={'hiw-stage hiw-notify' + (step >= 1 && step < 3 ? ' is-ringing' : '') + (step === 2 || step === 3 ? ' is-tapped' : '') + (step >= 3 ? ' is-open' : '')} aria-hidden="true">
    <div className="hiw-phone"><span className="hiw-island" /><div className="hiw-screen">
      <div className="hiw-lock"><small>{now.toLocaleDateString(locale, { weekday: 'long', day: 'numeric', month: 'long' })}</small><b>{now.toLocaleTimeString(locale, { hour: '2-digit', minute: '2-digit' })}</b></div>
      <div className="hiw-banner"><span className="hiw-telegram"><svg viewBox="0 0 24 24"><path d="M21.5 4.3 2.9 11.5c-1.3.5-1.2 1.3-.2 1.6l4.7 1.5 1.8 5.6c.2.6.4.8.9.8.4 0 .6-.2.9-.5l2.3-2.2 4.8 3.5c.9.5 1.5.2 1.7-.8l3.1-14.6c.3-1.3-.5-1.9-1.4-1.6zM9 14.2l9.5-6c.5-.3.9-.1.5.2l-8 7.3-.3 3.3L9 14.2z" /></svg></span>
        {/* i18n-ignore-start: the app's name, Telegram's "bot" label and a place, as Telegram shows them */}
        <span><b>Marktplaats Monitor <small>{t.now}</small></b>{t.product} · {euro(5500)}<br />{t.banner(euro(2500))}</span></div>
      <div className="hiw-chat">
        <p className="hiw-chat-bar"><span className="hiw-avatar"><Lookout still bleed /></span><b>Marktplaats Monitor<small>bot</small></b></p>
        <div className="hiw-bubble"><span className="hiw-art"><Headphones /></span><p>
          <b>{t.title}</b>{t.similar(euro(5500), euro(8500))}<br /><i />{t.normal}<br />Utrecht · 12 km<u>{t.open}</u>
        </p></div>
        {/* i18n-ignore-end */}
      </div>
      <span className="hiw-tap" />
    </div></div>
  </div>;
}

const demos = [Ask, Scan, Notify];
export function HowItWorks() {
  const t = useT().howItWorks;
  return <ol className="hiw">
    {demos.map((Demo, index) => <li key={index} className="hiw-card"><Demo /><div className="hiw-text"><h3><span>{index + 1}</span>{t.cards[index][0]}</h3><p>{t.cards[index][1]}</p></div></li>)}
  </ol>;
}
