import { useEffect, useMemo, useRef, useState } from 'react';
import { BargainPile } from './BargainPile';
import { Doodle, type DoodleName } from './doodles';
import { HowItWorks } from './HowItWorks';
import { Hunts } from './Hunts';
import { useLang, useT } from './i18n';
import { searchIdeasFor } from './landingDemo';
import { drawLineArt } from './lineArt';
import { PeekingEyes } from './Lookout';
import { go, linkTo, routes, scrollToHash, withPrompt } from './router';
import { Questions } from './Questions';
import { ScamRound } from './ScamRound';
import { SiteFooter, SiteHeader } from './Site';
import type { API, Session } from './types';

// The texts of the search box. The default is the track section of the page's
// language (i18n/landing.ts); the dashboard passes its own.
export interface TrackCopy { label: string; placeholder: string; send: string; empty: string; examples: string[]; examplesLabel: string }
// Four different products from the list, picked fresh on every visit.
const pickIdeas = (ideas: readonly string[], count = 4) => [...ideas].map(idea => ({ idea, order: Math.random() })).sort((a, b) => a.order - b.order).slice(0, count).map(({ idea }) => idea);

const wait = (min: number, spread: number) => min + Math.random() * spread;
// Types product names into the placeholder the way a person would: uneven keystrokes,
// a short read, a quick erase, then a different product. Reduced motion gets one still name.
function useTypedPlaceholder(words: string[], active: boolean) {
  const [text, setText] = useState('');
  const key = words.join('|');
  useEffect(() => {
    if (!active || !words.length) return;
    const pick = (not = '') => { const pool = words.length > 1 ? words.filter(word => word !== not) : words; return pool[Math.floor(Math.random() * pool.length)]; };
    let word = pick(), shown = 0, erasing = false, timer = 0;
    if (window.matchMedia?.('(prefers-reduced-motion: reduce)').matches) { setText(word); return; }
    const tick = () => {
      let delay: number;
      if (!erasing && shown < word.length) { shown++; delay = word[shown - 1] === ' ' ? wait(140, 120) : Math.random() < .1 ? wait(260, 200) : wait(60, 90); }
      else if (!erasing) { erasing = true; delay = wait(1600, 700); }
      else if (shown > 0) { shown--; delay = wait(25, 25); }
      else { erasing = false; word = pick(word); delay = wait(400, 300); }
      setText(word.slice(0, shown));
      timer = window.setTimeout(tick, delay);
    };
    setText(''); timer = window.setTimeout(tick, 500);
    return () => window.clearTimeout(timer);
  }, [key, active]); // eslint-disable-line react-hooks/exhaustive-deps
  return text;
}

// The one question the product asks: what do you want to find cheap?
// With typing, the placeholder types those product names instead of showing copy.placeholder.
// initial is what the box starts with, as when coming back to it.
export function TrackBox({ id, copy: given, submit, busy = false, autoFocus = false, showLabel = false, examples = true, typing, initial = '' }: {
  id: string; copy?: TrackCopy; submit: (prompt: string) => void; busy?: boolean; autoFocus?: boolean; showLabel?: boolean; examples?: boolean; typing?: string[]; initial?: string;
}) {
  const fallback = useT().landing.track;
  const copy = given ?? fallback;
  const [prompt, setPrompt] = useState(initial);
  const [error, setError] = useState('');
  const typed = useTypedPlaceholder(typing ?? [], !!typing && !prompt && !busy);
  function send() {
    if (busy) return;
    if (!prompt.trim()) { setError(copy.empty); return; }
    setError(''); submit(prompt.trim());
  }
  return <form className="track-box" noValidate aria-busy={busy} onSubmit={event => { event.preventDefault(); send(); }}>
    <label htmlFor={id} className={showLabel ? 'track-label' : 'visually-hidden'}>{copy.label}</label>
    <div className="track-field">
      <textarea id={id} rows={1} maxLength={300} value={prompt} placeholder={typing?.length ? typed : copy.placeholder} autoFocus={autoFocus} disabled={busy}
        aria-invalid={!!error || undefined} aria-describedby={error ? id + '-error' : undefined}
        onChange={event => { setPrompt(event.target.value); if (error) setError(''); }}
        onKeyDown={event => { if (event.key === 'Enter' && !event.shiftKey && !event.nativeEvent.isComposing) { event.preventDefault(); send(); } }} />
      <button type="submit" className={'track-send' + (busy ? ' is-busy' : '')} aria-label={copy.send} disabled={busy}>
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M5 12h14 M13 6l6 6-6 6" /></svg>
      </button>
    </div>
    {error && <p id={id + '-error'} role="alert" className="field-error track-error">{error}</p>}
    {examples && <div className="track-examples" role="group" aria-label={copy.examplesLabel}>{copy.examples.map(example => <button key={example} type="button" className="track-chip" disabled={busy} onClick={() => { setPrompt(example); setError(''); document.getElementById(id)?.focus(); }}>{example}</button>)}</div>}
  </form>;
}

const reducedMotion = () => typeof window.matchMedia !== 'function' || window.matchMedia('(prefers-reduced-motion: reduce)').matches;
// Hero background: one line drawing of a Marktplaats find that faces the visitor,
// then turns once and redraws itself into the next. Reduced motion, and the
// small copy that closes the page, get the first drawing, still.
function LineArt({ still: fixed = false, className = 'line-art' }: { still?: boolean; className?: string }) {
  const ref = useRef<HTMLCanvasElement>(null);
  useEffect(() => {
    const canvas = ref.current;
    if (!canvas || typeof window.matchMedia !== 'function') return;
    const ctx = canvas.getContext('2d');
    if (!ctx) return;
    const still = fixed || reducedMotion();
    // Time only runs while it is painting, so it carries on where it left off
    // after the tab was hidden or the hero scrolled away.
    let frame = 0, seen = true, last = -1, seconds = 0;
    const paint = (now: number) => {
      frame = 0;
      if (last >= 0 && !still) seconds += Math.min(now - last, 100) / 1000;
      last = now;
      drawLineArt(ctx, canvas.clientWidth, canvas.clientHeight, seconds);
      if (!still && seen && !document.hidden) frame = requestAnimationFrame(paint);
    };
    const wake = () => { if (!frame) { last = -1; frame = requestAnimationFrame(paint); } };
    const sized = new ResizeObserver(() => {
      const ratio = Math.min(window.devicePixelRatio || 1, 2);
      canvas.width = Math.round(canvas.clientWidth * ratio); canvas.height = Math.round(canvas.clientHeight * ratio);
      ctx.setTransform(ratio, 0, 0, ratio, 0, 0);
      wake();
    });
    const shown = new IntersectionObserver(([entry]) => { seen = entry.isIntersecting; if (seen) wake(); });
    sized.observe(canvas); shown.observe(canvas);
    document.addEventListener('visibilitychange', wake);
    return () => { cancelAnimationFrame(frame); sized.disconnect(); shown.disconnect(); document.removeEventListener('visibilitychange', wake); };
  }, []);
  return <canvas ref={ref} className={className} aria-hidden="true" />;
}

const scamSigns = ['photos', 'account', 'parcel', 'far', 'link', 'tag'] as const satisfies readonly DoodleName[];

// "Gratis starten" and every product picked on this page go to the MCP question first.
const start = (prompt = '') => go(withPrompt(routes.start, prompt));

export function Landing({ session, api }: { session: Session | null; api: API }) {
  const lang = useLang();
  const { landing: t, common } = useT();
  const ideaList = searchIdeasFor(lang);
  const ideas = useMemo(() => pickIdeas(ideaList), [ideaList]);
  // The typed placeholder draws from the same list, minus the four chips already on the page.
  const typing = useMemo(() => ideaList.filter(idea => !ideas.includes(idea)), [ideaList, ideas]);
  const doodles = useRef<HTMLUListElement>(null);
  // Opened as /#veelgestelde-vragen from another page, the section exists only now.
  useEffect(() => { scrollToHash(); }, []);
  const ready = session?.required === true;
  // Until the session is known, the box is there but can't be used yet, so the
  // page doesn't move when it can. It mounts again then, to take the focus.
  const search = (id: string, examples: boolean, autoFocus = false) => session === null || ready ? <>
    {session === null && <p className="visually-hidden" role="status">{common.loading}</p>}
    <TrackBox key={ready ? 'ready' : 'waiting'} id={id} copy={id === 'hero-prompt' ? { ...t.track, examples: ideas } : { ...t.track, label: t.closingLabel }} showLabel={id === 'hero-prompt'} examples={examples} typing={typing} autoFocus={autoFocus} busy={!ready} submit={start} />
  </> : <p className="landing-status" role="alert">{t.sessionError}</p>;
  return <div className="landing" lang={lang}>
    <SiteHeader session={session} />
    <main className="landing-main" aria-busy={session === null}>
      <section className="hero" aria-labelledby="hero-title">
        <LineArt />
        <h1 id="hero-title">{t.heroTitle[0]} <span>{t.heroTitle[1]}</span></h1>
        {search('hero-prompt', true)}
      </section>

      <section id="hoe-het-werkt" className="how" aria-labelledby="how-title">
        <h2 id="how-title" className="offset-title">{t.howTitle[0]} <span>{t.howTitle[1]}</span></h2>
        <p className="how-lead">{t.howLead}</p>
        <HowItWorks />
      </section>

      <section className="hunts" aria-labelledby="hunts-title">
        <div className="hunts-head"><h2 id="hunts-title">{t.huntsTitle}</h2><p>{ready ? t.huntsReady : t.huntsIdle}</p></div>
        <Hunts ready={ready} start={start} />
      </section>

      <section className="bargain" aria-labelledby="bargain-title">
        <div className="bargain-text">
          <h2 id="bargain-title" className="offset-title">{t.bargainTitle[0]} <span>{t.bargainTitle[1]}</span></h2>
          <p>{t.bargainText}</p>
          <p>{t.bargainHint}</p>
        </div>
        <BargainPile />
      </section>

      <section className="scams" aria-labelledby="scams-title">
        <div className="scams-text">
          <h2 id="scams-title">{t.scamsTitle}</h2>
          <p>{t.scamsText}</p>
          <ul ref={doodles} className="doodles">{scamSigns.map(name => <li key={name} data-sign={name}><Doodle name={name} className="boil" /><span>{t.scamSigns[name]}</span></li>)}</ul>
          <p className="scams-more"><a {...linkTo(routes.tips)}>{t.moreTips} <span aria-hidden="true">→</span></a></p>
        </div>
        <ScamRound doodles={doodles} model={session?.ai_model} />
      </section>

      <Questions key={lang} api={api} mail={session?.mail !== false} />
    </main>
    <section className="closing" aria-labelledby="closing-title">
      <LineArt still className="closing-art" />
      <div className="closing-inner">
        <h2 id="closing-title">{t.closingTitle}</h2>
        {search('closing-prompt', false)}
      </div>
    </section>
    <SiteFooter session={session} />
    <Finale />
  </div>;
}

// The page ends on the name, huge, on an ink band. The logo's eyes peek up over
// its top edge once the band is half in view, and duck back when it leaves.
function Finale() {
  const ref = useRef<HTMLDivElement>(null);
  const [up, setUp] = useState(false);
  useEffect(() => {
    const band = ref.current;
    if (!band || typeof IntersectionObserver !== 'function' || reducedMotion()) { setUp(true); return; }
    const seen = new IntersectionObserver(([entry]) => {
      if (entry.intersectionRatio >= .5) setUp(true);
      else if (!entry.isIntersecting) setUp(false);
    }, { threshold: [0, .5] });
    seen.observe(band);
    return () => seen.disconnect();
  }, []);
  return <div ref={ref} className={'finale' + (up ? ' is-up' : '')} aria-hidden="true">
    <span className="finale-peek"><PeekingEyes /></span>
    {/* i18n-ignore: the app's name */}
    <p className="finale-name">Marktplaats Monitor</p>
  </div>;
}
