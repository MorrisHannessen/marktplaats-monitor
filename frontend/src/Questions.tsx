import { useEffect, useRef, useState, type FormEvent } from 'react';
import { APIError, mailOff } from './api';
import { useT } from './i18n';
import { Lookout } from './Lookout';
import { linkTo, routes } from './router';
import type { API } from './types';

// "Nog vragen?": the questions as a plain list, the answers in a Telegram chat
// with the bot on a phone (that's where the alerts arrive too). A click on a
// question sends it in the chat; the bot "types" for a moment, then answers.
// The chat opens with two questions already answered, so it is never empty.
// Below the list, a question of your own goes to us by email (POST
// /api/contact, sent through the outbox); while email is off it is the
// contact page instead.
//
// While nobody has touched it and it is in view, the chat plays by itself: the
// next question is typed into the message bar, sent, and answered, one after
// another. A tap on a question stops that for good. Reduced motion: no play.
// On a phone the chat drops the phone around it and the list comes under it.

type Line = { id: number; from: 'me' | 'bot'; text: string; time: string };
type Form = { state: 'closed' | 'open' | 'sending' | 'sent'; email: string; message: string; website: string; error: string };

const clock = (date = new Date()) => `${date.getHours()}:${String(date.getMinutes()).padStart(2, '0')}`;
const reducedMotion = () => typeof window.matchMedia !== 'function' || window.matchMedia('(prefers-reduced-motion: reduce)').matches;
// The questions answered when the page opens.
const OPENING = [0, 1];
// The chat keeps this many messages, so playing on doesn't grow it forever.
const KEEP = 12;
const closedForm: Form = { state: 'closed', email: '', message: '', website: '', error: '' };

export function Questions({ api, mail }: { api: API; mail: boolean }) {
  const { landing: t, common } = useT();
  const faqs = t.faqs;
  const [lines, setLines] = useState<Line[]>(() => {
    const time = clock();
    return OPENING.flatMap((i, n) => [{ id: 2 * n, from: 'me' as const, text: faqs[i][0], time }, { id: 2 * n + 1, from: 'bot' as const, text: faqs[i][1], time }]);
  });
  const [asked, setAsked] = useState<number[]>(OPENING);
  const [typing, setTyping] = useState(false);
  const [time, setTime] = useState(clock);
  const [form, setForm] = useState<Form>(closedForm);
  // The question being typed in the message bar while the chat plays by itself.
  const [draft, setDraft] = useState('');
  // While the chat plays by itself, screen readers don't hear it; a question
  // you ask yourself is read out.
  const [auto, setAuto] = useState(true);
  const [mailGone, setMailGone] = useState(false);
  const thread = useRef<HTMLDivElement>(null);
  const section = useRef<HTMLElement>(null);
  const phone = useRef<HTMLDivElement>(null);
  // Playing: on until someone asks a question themselves.
  const playing = useRef(true);
  const inView = useRef(false);
  const looping = useRef(false);
  const cursor = useRef(OPENING.length);
  const timers = useRef(new Set<number>());
  const nextId = useRef(lines.length);
  const busy = useRef(false);
  // What waits while the bot is still typing: a message sent meanwhile.
  const queue = useRef<[string, string, (() => void)?][]>([]);
  // After the form closes, the focus goes to the button that took its place.
  const opener = useRef<HTMLButtonElement>(null);
  const refocus = useRef(false);
  const alive = useRef(true);

  useEffect(() => {
    alive.current = true;
    const all = timers.current, tick = window.setInterval(() => setTime(clock()), 20000);
    return () => { alive.current = false; window.clearInterval(tick); all.forEach(id => window.clearTimeout(id)); };
  }, []);
  useEffect(() => { if (refocus.current && opener.current) { refocus.current = false; opener.current.focus(); } }, [form.state]);
  // New lines scroll the chat, not the page.
  const last = lines.at(-1)?.id;
  useEffect(() => { const box = thread.current; if (box) box.scrollTop = box.scrollHeight; }, [last, typing]);

  const later = (run: () => void, ms: number) => { const id = window.setTimeout(() => { timers.current.delete(id); run(); }, ms); timers.current.add(id); };
  const say = (from: Line['from'], text: string) => setLines(list => {
    const next = [...list, { id: nextId.current++, from, text, time: clock() }];
    return from === 'bot' ? next.slice(-KEEP) : next;
  });
  // You say something; the bot types for a moment and answers. One at a
  // time: what comes while it types waits its turn.
  const talk = (mine: string, answer: string, after?: () => void) => {
    if (busy.current) { queue.current.push([mine, answer, after]); return; }
    busy.current = true;
    say('me', mine);
    const done = () => { busy.current = false; after?.(); const next = queue.current.shift(); if (next) talk(...next); };
    if (reducedMotion()) { say('bot', answer); done(); return; }
    later(() => setTyping(true), 300);
    later(() => { setTyping(false); say('bot', answer); done(); }, 900 + Math.min(answer.length, 200) * 3);
  };
  const ask = (i: number) => {
    stopPlaying();
    // On a phone the list sits under the chat: bring the chat into view.
    const box = phone.current?.getBoundingClientRect();
    if (box && (box.bottom < 160 || box.top > window.innerHeight * .5)) phone.current?.scrollIntoView?.({ behavior: reducedMotion() ? 'auto' : 'smooth', block: 'center' });
    setAsked(list => [...list.filter(n => n !== i), i]);
    talk(faqs[i][0], faqs[i][1]);
  };
  function stopPlaying() {
    if (!playing.current) return;
    playing.current = false;
    setDraft('');
    setAuto(false);
  }
  // One round of play: type the next question, send it, wait for the answer,
  // give it time to be read, and go on while the chat is still in view.
  function play() {
    if (reducedMotion()) stopPlaying();
    if (!playing.current || !inView.current || busy.current || document.hidden) { looping.current = false; return; }
    looping.current = true;
    const i = cursor.current % faqs.length;
    cursor.current += 1;
    const [question, answer] = faqs[i];
    let typed = 0;
    const type = () => {
      if (!playing.current) { looping.current = false; return; }
      typed += 1;
      setDraft(question.slice(0, typed));
      if (typed < question.length) { later(type, 28 + Math.random() * 40); return; }
      later(() => {
        if (!playing.current) { looping.current = false; return; }
        setDraft('');
        setAsked(list => [...list.filter(n => n !== i), i]);
        talk(question, answer, () => later(play, 2600 + Math.min(answer.length, 260) * 14));
      }, 420);
    };
    later(type, 500);
  }
  // Play only while the chat is on screen; start again when it comes back.
  useEffect(() => {
    const node = phone.current;
    if (!node || reducedMotion() || typeof IntersectionObserver !== 'function') { playing.current = false; setAuto(false); return; }
    const seen = new IntersectionObserver(([entry]) => {
      inView.current = entry.intersectionRatio >= .35;
      if (inView.current && playing.current && !looping.current) { looping.current = true; later(play, 1400); }
    }, { threshold: [0, .35, .7] });
    seen.observe(node);
    // Back on this tab: go on where it stopped.
    const wake = () => { if (!document.hidden && inView.current && playing.current && !looping.current) { looping.current = true; later(play, 800); } };
    document.addEventListener('visibilitychange', wake);
    return () => { seen.disconnect(); document.removeEventListener('visibilitychange', wake); };
  }, []);
  const current = asked[asked.length - 1];

  const edit = (key: 'email' | 'message' | 'website', value: string) => setForm(f => ({ ...f, [key]: value, error: '' }));
  async function send(event: FormEvent) {
    event.preventDefault();
    if (form.state === 'sending') return;
    stopPlaying();
    const email = form.email.trim(), message = form.message.trim();
    setForm(f => ({ ...f, state: 'sending', error: '' }));
    try {
      await api('/api/contact', 'POST', { email, message, website: form.website });
    } catch (failure) {
      if (!alive.current) return;
      if (mailOff(failure)) setMailGone(true);
      setForm(f => ({ ...f, state: 'open', error: failure instanceof APIError ? failure.message : common.somethingWrong }));
      return;
    }
    if (!alive.current) return;
    refocus.current = true;
    setForm({ ...closedForm, state: 'sent', email });
    // The message shows in the chat as yours, with the bot's thanks.
    talk(message, t.faqSent(email));
  }

  const tick = <svg className="faq-ticks" viewBox="0 0 18 12" aria-hidden="true" focusable="false"><path d="M1 6.5 4.5 10 11 2M8 9.5l.5.5L15 2" /></svg>;
  // Touching, scrolling or tabbing into the section stops the play for good,
  // so nothing moves under someone who is reading or choosing.
  return <section ref={section} id="veelgestelde-vragen" className="faq" aria-labelledby="faq-title" onPointerDown={stopPlaying} onFocus={stopPlaying}>
    <div className="faq-head">
      <h2 id="faq-title">{t.faqTitle}</h2>
      <p className="faq-lead"><span className="faq-lead-wide">{t.faqLead}</span><span className="faq-lead-narrow">{t.faqLeadPhone}</span></p>
    </div>
    <div ref={phone} className="faq-phone" role="group" aria-label={t.faqPhone}>
      <div className="faq-screen">
        <div className="faq-status" aria-hidden="true">
          <span>{time}</span>
          <svg viewBox="0 0 58 12" focusable="false"><rect x="0" y="8" width="3" height="4" rx="1" /><rect x="5" y="5.5" width="3" height="6.5" rx="1" /><rect x="10" y="3" width="3" height="9" rx="1" /><rect x="15" y="0" width="3" height="12" rx="1" /><rect className="faq-battery" x="31" y="1" width="22" height="10" rx="3" /><rect x="33" y="3" width="15" height="6" rx="1.5" /><rect x="54.5" y="4" width="1.8" height="4" rx=".9" opacity=".5" /></svg>
        </div>
        <div className="faq-chat-top">
          <svg className="faq-back" viewBox="0 0 12 20" aria-hidden="true" focusable="false"><path d="M10 2 2 10l8 8" /></svg>
          {/* i18n-ignore: the app's name */}
          <div className="faq-who"><b>Marktplaats Monitor</b><small>{typing ? t.faqTyping : t.faqBot}</small></div>
          <Lookout className="faq-avatar" />
        </div>
        <div ref={thread} className="faq-thread" aria-live={auto ? 'off' : 'polite'} onWheel={stopPlaying} onTouchStart={stopPlaying}>
          <span className="faq-day" aria-hidden="true">{t.faqToday}</span>
          {lines.map(line => <p key={line.id} className={'faq-msg is-' + line.from}>{line.text}<time aria-hidden="true">{line.time}</time></p>)}
        </div>
        {/* The message bar: the question being typed, like you would. */}
        <div className={'faq-compose' + (draft ? ' is-typing' : '')} aria-hidden="true">
          <span className="faq-compose-field"><span className="faq-compose-text">{draft || t.faqMessagePlaceholder}</span></span>
          <span className="faq-compose-send"><svg viewBox="0 0 24 24" focusable="false"><path d="M4 12 20 4l-4 16-4-6z M12 14l8-10" /></svg></span>
        </div>
      </div>
    </div>
    <ul className="faq-list" aria-label={t.faqQuestions}>{faqs.map(([question], i) => <li key={question}>
      <button type="button" className={i === current ? 'is-current' : asked.includes(i) ? 'is-asked' : ''} aria-current={i === current ? 'true' : undefined} onClick={() => ask(i)}>
        <span>{question}</span>{tick}
      </button>
    </li>)}</ul>

    <div className="faq-write">
      {!mail || mailGone ? <>
        {form.error && <p className="faq-error" role="alert">{form.error}</p>}
        <p className="faq-other">{t.faqOther} <a {...linkTo(routes.contact)}>{t.faqContact}</a></p>
      </> : form.state === 'closed' ? <p className="faq-other">{t.faqOther} <button ref={opener} type="button" className="faq-open" onClick={() => { stopPlaying(); setForm(f => ({ ...f, state: 'open' })); }}>{t.faqContact}</button></p>
        : form.state === 'sent' ? <p className="faq-other" role="status">{t.faqSentNote} <button ref={opener} type="button" className="faq-open" onClick={() => setForm({ ...closedForm, state: 'open', email: form.email })}>{t.faqAnother}</button></p>
        : <form className="faq-form" onSubmit={event => void send(event)} aria-busy={form.state === 'sending'}>
          <p className="faq-other">{t.faqOther}</p>
          <label className="field"><span>{t.faqEmail}</span>
            <input type="email" name="email" required autoComplete="email" maxLength={254} value={form.email} onChange={event => edit('email', event.target.value)} autoFocus />
          </label>
          <label className="field"><span>{t.faqMessage}</span>
            <textarea name="message" required minLength={10} maxLength={4000} rows={4} value={form.message} aria-describedby="faq-message-hint" onChange={event => edit('message', event.target.value)} />
          </label>
          <p id="faq-message-hint" className="faq-hint">{t.faqMessageHint}</p>
          {/* Left empty by people, filled in by bots: the server then sends nothing. */}
          <div className="faq-trap" aria-hidden="true">
            <input type="text" name="leave_empty" tabIndex={-1} autoComplete="off" value={form.website} onChange={event => edit('website', event.target.value)} />
          </div>
          {form.error && <p className="faq-error" role="alert">{form.error}</p>}
          <div className="faq-actions">
            <button type="submit" className="primary" disabled={form.state === 'sending'}>{form.state === 'sending' ? t.faqSending : t.faqSend}</button>
            <button type="button" className="secondary" disabled={form.state === 'sending'} onClick={() => { refocus.current = true; setForm(closedForm); }}>{t.faqCancel}</button>
          </div>
        </form>}
    </div>
  </section>;
}
