import { useEffect, useMemo, useRef, useState, type CSSProperties, type RefObject } from 'react';
import type { DoodleName } from './doodles';
import { useLang, useT } from './i18n';
import { scamRound } from './landingDemo';
import { RiskCard, scamPercent, signOf, type Demo } from './RiskCard';

// "En oplichters vallen op": the app's own scam card, going round made-up
// listings. Each is read, stamped and marked; then it goes onto a pile behind
// the next one, with a tab that shows its score. The drawings above the card
// (`doodles`, one per sign) hop when their sign turns up. The round keeps
// going; it only waits while the mouse or the focus is on the card. With
// reduced motion it shows the first card, still.

const reducedMotion = () => typeof window.matchMedia !== 'function' || window.matchMedia('(prefers-reduced-motion: reduce)').matches;
// How many checked cards the pile shows.
const PILE = 3;

// model: the model the AI checks use now (GET /api/session), so the
// stamps say it; an older server leaves it out.
export function ScamRound({ doodles, model }: { doodles: RefObject<HTMLUListElement | null>; model?: string }) {
  const lang = useLang(), t = useT().landing;
  const deals = useMemo(() => scamRound(lang, model || undefined), [lang, model]);
  const [still, setStill] = useState(reducedMotion);
  useEffect(() => {
    if (typeof window.matchMedia !== 'function') return;
    const query = window.matchMedia('(prefers-reduced-motion: reduce)'), change = () => setStill(query.matches);
    query.addEventListener('change', change);
    return () => query.removeEventListener('change', change);
  }, []);
  // turn counts up; the card shown is deals[turn % 4]. leaving is the card
  // going onto the pile; filed are the turns on it, the newest last.
  const [turn, setTurn] = useState(0);
  const [leaving, setLeaving] = useState<number | null>(null);
  const [filed, setFiled] = useState<number[]>([]);
  // What holds the round: the mouse on the card, the focus in it.
  const holds = useRef({ pointer: false, focus: false }), waiting = useRef(false), timer = useRef(0);
  useEffect(() => () => window.clearTimeout(timer.current), []);
  const deal = (n: number) => deals[n % deals.length];

  const next = () => {
    const { pointer, focus } = holds.current;
    if (pointer || focus) { waiting.current = true; return; }
    waiting.current = false;
    doodles.current?.querySelectorAll('.is-hit').forEach(item => item.classList.remove('is-hit'));
    setLeaving(turn);
    setFiled(list => [...list, turn].slice(-(PILE + 1)));
    setTurn(turn + 1);
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setLeaving(null), 520);
  };
  const hold = (what: 'pointer' | 'focus', on: boolean) => {
    holds.current[what] = on;
    if (!on && waiting.current) next();
  };
  const hop = (sign: DoodleName, hit: boolean) => {
    const item = doodles.current?.querySelector<HTMLElement>(`[data-sign="${sign}"]`);
    if (!item) return;
    item.classList.remove('is-hop');
    void item.offsetWidth;
    item.classList.add('is-hop');
    if (hit) item.classList.add('is-hit');
  };
  const demo = (n: number): Demo => {
    const scam = deal(n).scam!;
    return { hop, done: next, doodles, ruleSigns: scam.ai ? scam.reasons.map((text, i) => signOf(text, scam.rules?.[i])).filter((sign): sign is DoodleName => !!sign) : [] };
  };
  const card = (n: number) => <RiskCard key={lang} scam={deal(n).scam} deal={deal(n)} demo={still ? undefined : demo(n)} />;

  return <figure className="scams-card">
    <figcaption className="visually-hidden">{t.scamsFigure}</figcaption>
    {/* A tap is no hover: on touch only the focus holds it. */}
    <div className="scams-slot" onPointerEnter={event => { if (event.pointerType !== 'touch') hold('pointer', true); }} onPointerLeave={() => hold('pointer', false)}
      onFocus={() => hold('focus', true)} onBlur={event => { if (!event.currentTarget.contains(event.relatedTarget as Node | null)) hold('focus', false); }}>
      <div className="scams-pile" aria-hidden="true">{filed.map((n, i) => {
        const depth = filed.length - 1 - i, scam = deal(n).scam!;
        return <div key={n} className={`scams-sheet ${scam.level}${depth >= PILE ? ' is-gone' : ''}`} data-depth={Math.min(depth, PILE - 1)} style={{ '--tab': `${18 + (n % PILE) * 42}px` } as CSSProperties}>
          <span className="scams-tab"><b>{scamPercent(scam)}%</b>{deal(n).product.city}</span>
        </div>;
      })}</div>
      {leaving !== null && <div key={leaving} className="scams-turn is-out" aria-hidden="true" inert>{card(leaving)}</div>}
      <div key={turn} className={'scams-turn' + (turn ? ' is-drop' : '')}>{card(turn)}</div>
    </div>
  </figure>;
}
