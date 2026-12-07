import { useCallback, useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { APIError } from './api';
import type { API } from './types';
import { useT, type Messages } from './i18n';
import { useFormat, type Format } from './i18n/format';

// The AI buyer's negotiations on the dashboard (#80), as in
// .impeccable/mockups/onderhandelingen-schets.html (variant A): a page of its
// own with a list and the conversation, and a Wacht op jou card on top of the
// Dashboard. Admins only until #83. Nothing here sends to Marktplaats itself:
// what the user writes waits in the queue until #75 sends it.

interface Send { kind: 'message' | 'bid' | 'withdraw_bid'; text?: string; amount_cents?: number }
interface Step { send?: Send[]; to?: string; agreed_cents?: number; reason?: string }
export interface Approval {
  id: string; negotiation_id: string; kind: string; spends_money: boolean; note: string; step: Step | null;
  created_ms: number; expires_ms: number; status: string; answer?: string; answer_text?: string; answered_via?: string;
}
interface NegotiationEvent {
  seq: number; id: string; at_ms: number; kind: string; actor: string; body?: string; amount_cents?: number;
  state_from?: string; state_to?: string; approval_id?: string; reason?: string; data?: { answer?: string; via?: string; at_ms?: number };
}
interface Action { id: string; kind: Send['kind']; text?: string; amount_cents?: number; made_by: string; status: string; created_ms: number; error?: string }
// A planned pickup (#81): when, where, and with whom.
export interface Pickup { at_ms: number; place: string; seller_name?: string; failed?: boolean }
export interface Negotiation {
  id: string; product_id: string; product: string; item_id: string; title: string; url: string;
  asking_cents: number | null; usual_cents: number | null; state: string; resume_state?: string; pickup?: Pickup | null; driver: 'ai' | 'user'; paused: boolean; dry_run: boolean;
  agreed_cents: number | null; created_ms: number; updated_ms: number; finished_ms: number | null;
  question: Approval | null; last_event: NegotiationEvent | null;
}
interface Detail extends Negotiation { rules: { price?: { max_cents?: number | null } } | null; events: NegotiationEvent[]; actions: Action[] }
interface List { items: Negotiation[]; next: string }

type Text = Messages['negotiations'];
const finalStates = new Set(['done', 'lost', 'cancelled', 'stopped']);
const POLL_MS = 30_000;
const newKey = () => crypto.randomUUID();
// An amount in euros as people type it, in cents: "265", "265,50", "1.250",
// "1.250,50", "€ 1250" or "265.50". Null for anything else: with a comma,
// dots only group thousands ("1.2,50" is no amount).
export function parseEuro(text: string): number | null {
  let t = text.replace(/[€\s]/g, '');
  if (t.includes(',')) {
    if (!/^(\d{1,3}(\.\d{3})+|\d+),\d{1,2}$/.test(t)) return null;
    t = t.replace(/\./g, '').replace(',', '.');
  } else if (/^\d{1,3}(\.\d{3})+$/.test(t)) t = t.replace(/\./g, '');
  if (!/^\d+(\.\d{1,2})?$/.test(t)) return null;
  const cents = Math.round(Number(t) * 100);
  return cents > 0 ? cents : null;
}
// What the server said went wrong, or the general text.
const problem = (failure: unknown, common: string) => failure instanceof Error && failure.message ? failure.message : common;
const code = (failure: unknown) => failure instanceof APIError ? String(failure.body.code ?? '') : '';
// A question that can still be answered: open and not past its time.
export const live = (q: Approval | null | undefined): q is Approval => !!q && q.status === 'open' && q.expires_ms > Date.now();

// Runs load now, every POLL_MS and when the tab comes back, while on; again
// at once when key changes.
function usePoll(load: () => void, on: boolean, key = '') {
  const latest = useRef(load);
  latest.current = load;
  useEffect(() => {
    if (!on) return;
    latest.current();
    const timer = window.setInterval(() => latest.current(), POLL_MS);
    const back = () => { if (document.visibilityState === 'visible') latest.current(); };
    document.addEventListener('visibilitychange', back);
    return () => { window.clearInterval(timer); document.removeEventListener('visibilitychange', back); };
  }, [on, key]);
}

// The open questions, for the Dashboard card and the menu's count. off is set
// when the account can't use the AI buyer (403 buyer.off). Off (signed out)
// forgets them, and a reply that comes back after that, or after a newer
// load, is dropped: the next account never sees them.
function useList(api: API, on: boolean, view: 'waiting' | 'pickups') {
  const [items, setItems] = useState<Negotiation[]>([]);
  const [off, setOff] = useState(false);
  const gen = useRef(0);
  useEffect(() => { gen.current++; if (!on) { setItems([]); setOff(false); } }, [on]);
  const load = useCallback(() => {
    const mine = ++gen.current;
    api<List>(`/api/negotiations?view=${view}`).then(list => { if (mine !== gen.current) return; setItems(list.items); setOff(false); })
      .catch(failure => { if (mine === gen.current && failure instanceof APIError && failure.status === 403) { setItems([]); setOff(true); } });
  }, [api, view]);
  usePoll(load, on);
  return { items: on && !off ? items : [], reload: load };
}
export function useWaiting(api: API, on: boolean) {
  const list = useList(api, on, 'waiting');
  return { items: list.items.filter(n => live(n.question)), reload: list.reload };
}
// The planned pickups, for the Dashboard's Ophalen card (#144).
export function usePickups(api: API, on: boolean) {
  const list = useList(api, on, 'pickups');
  return { items: list.items.filter(n => pickupOf(n)), reload: list.reload };
}

// The pickup (#81, #144): where the map link goes, as in Telegram.
export const PICKUP_MAP = 'https://www.google.com/maps/search/?api=1&query=';
// The planned pickup, if the negotiation has one now that the user hasn't
// answered with Niet gelukt: also while a question waits, never after the end.
export const pickupOf = (n: Negotiation) => n.pickup && !n.pickup.failed && !finalStates.has(n.state)
  && (n.state === 'pickup_planned' || n.state === 'waiting_for_you' && n.resume_state === 'pickup_planned') ? n.pickup : null;
// Pickup times are Dutch times, as the seller agreed them and Telegram shows
// them, wherever the device is.
const ZONE = 'Europe/Amsterdam';
const dayKeyOf = new Intl.DateTimeFormat('en-CA', { timeZone: ZONE, year: 'numeric', month: '2-digit', day: '2-digit' });
// The day of ms in Amsterdam as YYYY-MM-DD, and the one after a day.
const dayKey = (ms: number) => dayKeyOf.format(ms);
const nextDay = (key: string) => { const [y, m, d] = key.split('-').map(Number); return new Date(Date.UTC(y, m - 1, d + 1)).toISOString().slice(0, 10); };
// On the Dashboard from the day before, until the user answers.
export const pickupSoon = (p: Pickup, now = Date.now()) => dayKey(p.at_ms) <= nextDay(dayKey(now));
// When, in words: vandaag, morgen or the day, and the time.
function pickupWhen(ms: number, t: Text, lang: string) {
  const time = new Date(ms).toLocaleTimeString(lang, { hour: '2-digit', minute: '2-digit', timeZone: ZONE });
  const day = dayKey(ms), today = dayKey(Date.now());
  const date = day === today ? t.today : day === nextDay(today) ? t.tomorrow
    : new Date(ms).toLocaleDateString(lang, { weekday: 'short', day: 'numeric', month: 'short', timeZone: ZONE });
  return { date, time, both: `${date} ${time}` };
}
// Whether the time of ms has come, and again when it does.
function useDue(ms: number) {
  const [due, setDue] = useState(() => ms <= Date.now());
  const [tick, setTick] = useState(0);
  useEffect(() => {
    const left = ms - Date.now();
    setDue(left <= 0);
    if (left <= 0) return;
    // A timer can't wait longer than about 24 days: then it looks again.
    const timer = window.setTimeout(() => left > 2_000_000_000 ? setTick(n => n + 1) : setDue(true), Math.min(left, 2_000_000_000));
    return () => window.clearTimeout(timer);
  }, [ms, tick]);
  return due;
}


// What Ja does: the same words as in Telegram (internal/monitor/buyer_text.go).
export function yesDoes(step: Step | null, t: Text, format: Format) {
  const parts: string[] = [];
  for (const send of step?.send ?? []) {
    if (send.kind === 'bid' && send.amount_cents) parts.push(t.does.bid(format.euro(send.amount_cents)));
    else if (send.kind === 'message' && send.text) parts.push(t.does.message(send.text));
    else if (send.kind === 'withdraw_bid') parts.push(t.does.withdraw);
  }
  const to = step?.to;
  if (to === 'agreed' && step?.agreed_cents) parts.push(t.does.agree(format.euro(step.agreed_cents)));
  else if (to === 'lost' || to === 'stopped' || to === 'done') parts.push(t.does[to]);
  else if (to && t.state[to]) parts.push(t.does.state(t.state[to].toLowerCase()));
  return parts.length ? parts.join(' · ') : t.does.nothing;
}


const clock = (ms: number, lang: string) => {
  const at = new Date(ms), today = new Date();
  const time = at.toLocaleTimeString(lang, { hour: '2-digit', minute: '2-digit' });
  return at.toDateString() === today.toDateString() ? time : `${at.toLocaleDateString(lang, { day: 'numeric', month: 'short' })} ${time}`;
};

// Why it went quiet, if it did: 30 days (a notice, or a stop before money
// moved) or 180 days (a stop after).
function idleWord(e: NegotiationEvent | null | undefined, t: Text) {
  if (!e) return '';
  if (e.reason === 'idle_long') return t.idleLong;
  return e.kind === 'idle' || e.reason === 'idle' ? t.idle : '';
}

// A state event in words: a corrected price says the new one.
function stateLine(e: NegotiationEvent, t: Text, euro: (c?: number) => string) {
  if (e.reason === 'price_changed' && e.amount_cents) return t.priceChanged(euro(e.amount_cents));
  const to = e.state_to ?? '';
  const word = to === 'agreed' && e.amount_cents ? t.agreedAt(t.state.agreed, euro(e.amount_cents)) : t.state[to] ?? to;
  const why = e.reason ? t.reason[e.reason] : '';
  return t.movedTo(word) + (why ? ` · ${why}` : '');
}

// A negotiation's state as a dot and a word. Gone quiet comes before who
// drives or the price: that is why it stands still.
export function StateWord({ n }: { n: Negotiation }) {
  const t = useT().negotiations, format = useFormat();
  const final = finalStates.has(n.state), idle = idleWord(n.last_event, t), pickup = pickupOf(n);
  let tone = 'seller', word = t.state[n.state] ?? n.state;
  if (n.state === 'waiting_for_you') tone = 'you';
  else if (n.paused && !final) { tone = 'paused'; word = t.paused; }
  else if (pickup) { const due = pickup.at_ms <= Date.now(); tone = due ? 'you' : n.driver === 'user' ? 'user' : 'deal'; word = `${due ? t.pickupDue : t.pickup} · ${pickupWhen(pickup.at_ms, t, format.locale).both}`; }
  else if (idle) { tone = 'idle'; word = `${word} · ${idle}`; }
  else if (n.driver === 'user' && !final) { tone = 'user'; word = n.agreed_cents ? t.agreedAt(word, format.euro(n.agreed_cents)) : t.youDrive; }
  else if (n.agreed_cents && ['agreed', 'pickup_planned', 'ordered', 'paid', 'done'].includes(n.state)) { tone = 'deal'; word = t.agreedAt(word, format.euro(n.agreed_cents)); }
  else if (final) tone = n.state === 'done' ? 'deal' : 'idle';
  return <span className={`neg-state is-${tone}`}>{word}{n.dry_run && <span className="neg-dry">{t.dryRun}</span>}</span>;
}

// The last thing that happened, in one line.
function lastLine(e: NegotiationEvent | null, t: Text, format: Format) {
  if (!e) return '';
  const euro = (c?: number) => format.euro(c ?? 0);
  switch (e.kind) {
    case 'message_in': return t.last.seller(e.body ?? '');
    case 'bid_in': return t.last.sellerBid(euro(e.amount_cents));
    case 'message_out': return e.actor === 'user' ? t.last.you(e.body ?? '') : t.last.ai(e.body ?? '');
    case 'bid_out': return e.actor === 'user' ? t.last.youBid(euro(e.amount_cents)) : t.last.aiBid(euro(e.amount_cents));
    case 'reason': return e.reason ? `${t.ai} · ${e.reason}` : '';
    case 'state': return e.state_to ? stateLine(e, t, euro) : '';
    case 'idle': return idleWord(e, t);
    case 'pickup': return e.data?.at_ms ? t.pickupPlanned(pickupWhen(e.data.at_ms, t, format.locale).both) : '';
    case 'pickup_cleared': return e.actor === 'user' ? t.pickupCleared : t.pickupUnconfirmed;
    default: { const word = t.event[e.kind]; return typeof word === 'string' ? word : ''; }
  }
}

function Row({ n, selected, open }: { n: Negotiation; selected: boolean; open: (id: string) => void }) {
  const t = useT().negotiations, format = useFormat();
  // Paid only when it went through; an agreed price that ended otherwise wasn't paid.
  const paid = n.agreed_cents && n.state === 'done';
  const pct = paid && n.usual_cents ? Math.round((1 - n.agreed_cents! / n.usual_cents) * 100) : null;
  return <li><button type="button" data-neg={n.id} className={'neg-row' + (selected ? ' is-selected' : '')} aria-current={selected ? 'true' : undefined} onClick={() => open(n.id)}>
    <b className="neg-row-title">{n.title}</b>
    <span className="neg-row-when">{clock(n.finished_ms ?? n.updated_ms, format.locale)}</span>
    <StateWord n={n} />
    {paid ? <span className="neg-row-paid">
      <span>{n.usual_cents ? t.paidUsual(format.euro(n.agreed_cents!), format.euro(n.usual_cents)) : t.paidOnly(format.euro(n.agreed_cents!))}</span>
      {pct !== null && pct !== 0 && <span className={pct > 0 ? 'is-under' : 'is-over'}> · {pct > 0 ? t.under(pct) : t.over(-pct)}</span>}
    </span> : <span className="neg-row-last">{lastLine(n.last_event, t, format) || n.product}</span>}
  </button></li>;
}

// Zelf antwoorden: the user's own answer to a question. choice offers "Zeg
// tegen de AI" (instruct) next to "Stuur zelf" (write); without it, the
// answer is always an instruction. The user picked the choice (Q7 A).
export const OWN_ANSWER_CHOICE = true;
function OwnAnswer({ busy, send, cancel, choice = OWN_ANSWER_CHOICE }: { busy: boolean; send: (answer: 'instruct' | 'write', text: string) => void; cancel: () => void; choice?: boolean }) {
  const t = useT().negotiations;
  const [kind, setKind] = useState<'instruct' | 'write'>('instruct');
  const [text, setText] = useState('');
  const field = useRef<HTMLTextAreaElement>(null);
  useEffect(() => { field.current?.focus(); }, []);
  return <form className="neg-own" onSubmit={event => { event.preventDefault(); if (text.trim() && !busy) send(choice ? kind : 'instruct', text.trim()); }}>
    <p className="neg-own-title">{t.ownTitle}</p>
    {choice && <div className="neg-kind" role="radiogroup" aria-label={t.ownTitle}>
      {(['instruct', 'write'] as const).map(k => <button key={k} type="button" role="radio" aria-checked={kind === k} className={kind === k ? 'is-on' : undefined} onClick={() => setKind(k)}>{k === 'instruct' ? t.ownInstruct : t.ownWrite}</button>)}
    </div>}
    <textarea ref={field} rows={3} maxLength={2000} value={text} readOnly={busy} aria-label={kind === 'write' && choice ? t.ownWrite : t.ownInstruct} placeholder={kind === 'write' && choice ? t.ownWriteHint : t.ownInstructHint} onChange={event => setText(event.target.value)} />
    <div className="neg-buttons"><button type="submit" className="primary" disabled={busy || !text.trim()}>{t.ownSend}</button><button type="button" className="secondary" disabled={busy} onClick={cancel}>{t.cancel}</button></div>
  </form>;
}

// What came of an answer: shown by the card's parent, since the question
// itself goes away once answered (here or elsewhere).
export interface Note { text: string; good: boolean }
export const NoteLine = ({ note }: { note: Note | null }) => note && <p className={note.good ? 'neg-note is-good' : 'neg-note'} role={note.good ? 'status' : 'alert'}>{note.text}</p>;

// What happened to a question that can't be answered any more; null when the
// trouble is something else (a timeout, the server).
function answerProblem(failure: unknown, t: Text) {
  switch (code(failure)) {
    case 'buyer.approval_answered': return t.alreadyAnswered;
    case 'buyer.approval_expired': return t.expired;
    case 'buyer.approval_superseded': return t.superseded;
    case 'buyer.approval_no_longer_holds': return t.noLongerHolds;
    case 'buyer.approval_cancelled': return t.withdrawn;
    default: return null;
  }
}

// The question: what the AI wants to do, and Ja, Nee, Zelf antwoorden and
// Pauzeer. It is answered once, wherever: a press on an old one says so. Past
// its time it says so too, without the buttons.
export function AskCard({ api, n, question, sellerSaid, max, compact, done }: {
  api: API; n: Negotiation; question: Approval; sellerSaid?: { text?: string; cents?: number }; max?: number | null; compact?: boolean; done: (note: Note | null) => void;
}) {
  const { negotiations: t, common } = useT(), format = useFormat();
  const [busy, setBusy] = useState(false);
  const [own, setOwn] = useState(false);
  const [expired, setExpired] = useState(() => !live(question));
  useEffect(() => {
    const left = question.expires_ms - Date.now();
    if (left <= 0) { setExpired(true); return; }
    const timer = window.setTimeout(() => setExpired(true), Math.min(left, 2_000_000_000));
    return () => window.clearTimeout(timer);
  }, [question.expires_ms]);
  const does = yesDoes(question.step, t, format);
  const answer = async (body: { answer: string; text?: string }) => {
    if (busy) return;
    setBusy(true);
    let note: Note, keep = false;
    try {
      await api(`/api/approvals/${question.id}/answer`, 'POST', body);
      note = { text: body.answer === 'yes' ? t.saidYes(does) : body.answer === 'no' ? t.saidNo : body.answer === 'write' ? t.sentWrite : t.sentInstruct, good: true };
    } catch (failure) {
      const known = answerProblem(failure, t);
      // Not about the question: Zelf antwoorden stays open with its text, to try again.
      keep = !known;
      note = { text: known ?? problem(failure, common.somethingWrong), good: false };
    }
    setBusy(false);
    if (!keep) setOwn(false);
    done(note);
  };
  // Pauzeer pauses only while this question still asks, as in Telegram.
  const pause = async () => {
    if (busy) return;
    setBusy(true);
    let note: Note | null = null;
    try { await api(`/api/approvals/${question.id}/pause`, 'POST', {}); }
    catch (failure) { note = { text: answerProblem(failure, t) ?? problem(failure, common.somethingWrong), good: false }; }
    setBusy(false); done(note);
  };
  const prices = [n.asking_cents !== null && t.askingPrice(format.euro(n.asking_cents)), max && t.max(format.euro(max))].filter(Boolean).join(' · ');
  return <section className={'neg-ask' + (compact ? ' is-compact' : '')} aria-label={t.waiting}>
    <p className="neg-ask-head"><span>{t.waiting}</span><span>{t.until(clock(question.expires_ms, format.locale))}</span></p>
    <h4>{n.title}</h4>
    {prices && <p className="neg-ask-meta">{prices}</p>}
    {sellerSaid?.text ? <blockquote>{t.sellerSaid(sellerSaid.text)}</blockquote> : sellerSaid?.cents ? <blockquote>{t.sellerBid(format.euro(sellerSaid.cents))}</blockquote> : question.note && <blockquote>{question.note}</blockquote>}
    <p className="neg-ask-does"><b>{t.yesDoes}</b> {does}</p>
    {expired ? <p className="neg-note" role="status">{t.expired}</p>
      : own ? <OwnAnswer busy={busy} send={(kind, text) => void answer({ answer: kind, text })} cancel={() => setOwn(false)} />
      : <div className="neg-buttons is-grid">
        <button type="button" className="primary" disabled={busy} onClick={() => void answer({ answer: 'yes' })}>{t.yes}</button>
        <button type="button" className="secondary" disabled={busy} onClick={() => void answer({ answer: 'no' })}>{t.no}</button>
        <button type="button" className="secondary" disabled={busy} onClick={() => setOwn(true)}>{t.own}</button>
        <button type="button" className="secondary neg-quiet" disabled={busy} onClick={() => void pause()}>{t.pause}</button>
      </div>}
  </section>;
}

// What the seller said last, when that is the last thing that happened.
const sellerOf = (e: NegotiationEvent | null | undefined) => e && (e.kind === 'message_in' || e.kind === 'bid_in') ? { text: e.body, cents: e.amount_cents } : undefined;

// The Dashboard's card: the newest question that can still be answered, and
// how many more wait.
export function WaitingCard({ api, waiting, reload, openAll, open }: { api: API; waiting: Negotiation[]; reload: () => void; openAll: () => void; open: (id: string) => void }) {
  const t = useT().negotiations;
  const [note, setNote] = useState<Note | null>(null);
  const asks = waiting.filter(n => live(n.question));
  const first = asks[0];
  if (!first?.question) return note && <div className="neg-card"><NoteLine note={note} /></div>;
  return <div className="neg-card">
    <NoteLine note={note} />
    <AskCard key={first.question.id} api={api} n={first} question={first.question} sellerSaid={sellerOf(first.last_event)} compact done={result => { setNote(result); reload(); }} />
    <p className="neg-card-foot">
      {asks.length > 1 && <button type="button" className="link-button" onClick={() => open(asks[1].id)}>{t.cardMore(asks.length - 1)}</button>}
      <button type="button" className="link-button" onClick={openAll}>{t.all}</button>
    </p>
  </div>;
}

// The pickup: when, where (with a map link) and with whom. Before its time
// the user can say Lukt niet; from its time on, Gelukt or Niet gelukt, as in
// Telegram. Lukt niet and Niet gelukt ask once more. compact is the
// Dashboard's, with the listing's title.
export function PickupCard({ api, n, compact, online = true, done }: { api: API; n: Negotiation; compact?: boolean; online?: boolean; done: (note: Note | null) => void }) {
  const { negotiations: t, common } = useT(), format = useFormat();
  const pickup = pickupOf(n)!;
  const due = useDue(pickup.at_ms);
  const [busy, setBusy] = useState(false);
  const [confirm, setConfirm] = useState<'cant' | 'failed' | null>(null);
  const when = pickupWhen(pickup.at_ms, t, format.locale);
  // Annuleren gives the focus back to the button that asked.
  const asked = useId();
  const cantButton = useRef<HTMLButtonElement>(null), failedButton = useRef<HTMLButtonElement>(null);
  const backTo = useRef<'cant' | 'failed' | null>(null);
  useEffect(() => {
    if (confirm || !backTo.current) return;
    (backTo.current === 'cant' ? cantButton : failedButton).current?.focus();
    backTo.current = null;
  }, [confirm]);
  const cancel = () => { backTo.current = confirm; setConfirm(null); };
  // Lukt niet is for before the time: its question goes when the time comes.
  useEffect(() => { if (due) setConfirm(c => c === 'cant' ? null : c); }, [due]);
  // Who plans again after Lukt niet: the AI (once resumed, when paused), or
  // the user who drives.
  const aiPlans = n.driver === 'ai';
  const send = async (what: 'cant' | 'done' | 'failed') => {
    if (busy) return;
    setBusy(true);
    let note: Note;
    try {
      await api(`/api/negotiations/${n.id}/pickup/${what}`, 'POST', { at_ms: pickup.at_ms, place: pickup.place });
      note = { text: what === 'cant' ? (aiPlans ? t.pickupCantNote : t.pickupCantSelfNote) : what === 'done' ? t.pickupDoneNote : t.pickupFailedNote, good: true };
    } catch (failure) {
      const c = code(failure);
      note = { text: c === 'buyer.no_pickup' ? t.pickupMoved : c === 'buyer.pickup_time' ? t.pickupTime : problem(failure, common.somethingWrong), good: false };
    }
    setBusy(false); setConfirm(null); done(note);
  };
  const right = compact ? n.title : n.agreed_cents ? t.agreedAt(t.state.agreed, format.euro(n.agreed_cents)) : '';
  const who = [pickup.seller_name && t.withSeller(pickup.seller_name), compact && n.agreed_cents && format.euro(n.agreed_cents)].filter(Boolean).join(' · ');
  return <section className={'neg-pickup' + (due ? ' is-due' : '')} aria-label={due ? t.pickupDue : t.pickup}>
    <p className="neg-pickup-head"><span>{due ? t.pickupDue : t.pickup}{n.dry_run && <span className="neg-dry">{t.dryRun}</span>}</span>{right && <span>{right}</span>}</p>
    <p className="neg-pickup-when">{when.date} · {when.time}</p>
    {pickup.place && <p className="neg-pickup-where"><a href={PICKUP_MAP + encodeURIComponent(pickup.place)} target="_blank" rel="noreferrer">{pickup.place}<span aria-hidden="true"> ↗</span><span className="visually-hidden"> {t.mapNew}</span></a></p>}
    {who && <p className="neg-pickup-who">{who}</p>}
    {confirm ? <div className="neg-confirm" role="alertdialog" aria-label={confirm === 'cant' ? t.pickupCant : t.pickupFailed} aria-describedby={asked}>
      <p id={asked}>{confirm === 'cant' ? (aiPlans ? t.pickupCantConfirm : t.pickupCantSelfConfirm)(when.both, pickup.seller_name ?? '') : t.pickupFailedConfirm}</p>
      <div className="neg-buttons"><button type="button" className="primary" disabled={busy || !online} onClick={() => void send(confirm)}>{confirm === 'cant' ? t.pickupCantYes : t.pickupFailedYes}</button><button type="button" className="secondary" autoFocus disabled={busy} onClick={cancel}>{t.cancel}</button></div>
    </div>
      : due ? <div className="neg-buttons is-grid">
        <button type="button" className="primary" disabled={busy || !online} onClick={() => void send('done')}>{t.pickupDone}</button>
        <button type="button" ref={failedButton} className="secondary" disabled={busy || !online} onClick={() => setConfirm('failed')}>{t.pickupFailed}</button>
      </div>
      : <div className="neg-buttons">
        <button type="button" ref={cantButton} className="secondary" disabled={busy || !online} onClick={() => setConfirm('cant')}>{t.pickupCant}</button>
      </div>}
  </section>;
}

// The Dashboard's Ophalen card: the first pickup from the day before until
// the user answers, and how many more come.
export function PickupsCard({ api, pickups, online = true, reload, open }: { api: API; pickups: Negotiation[]; online?: boolean; reload: () => void; open: (id: string) => void }) {
  const t = useT().negotiations, format = useFormat();
  const [note, setNote] = useState<Note | null>(null);
  // What came of an answer shows a while, not above the next pickup for good.
  useEffect(() => {
    if (!note) return;
    const timer = window.setTimeout(() => setNote(null), 10_000);
    return () => window.clearTimeout(timer);
  }, [note]);
  const soon = pickups.filter(n => { const p = pickupOf(n); return p && !n.dry_run && pickupSoon(p); }).sort((a, b) => pickupOf(a)!.at_ms - pickupOf(b)!.at_ms);
  const first = soon[0];
  if (!first) return note && <div className="neg-card"><NoteLine note={note} /></div>;
  return <div className="neg-card">
    <NoteLine note={note} />
    <PickupCard key={first.id + pickupOf(first)!.at_ms} api={api} n={first} compact online={online} done={result => { setNote(result); reload(); }} />
    <p className="neg-card-foot"><button type="button" className="link-button" onClick={() => open(first.id)}>{t.toThread}</button></p>
    {soon.length > 1 && <ul className="neg-card-more" aria-label={t.pickupMore(soon.length - 1)}>
      {soon.slice(1).map(n => <li key={n.id}><button type="button" className="link-button" onClick={() => open(n.id)}>{t.pickupNext(n.title, pickupWhen(pickupOf(n)!.at_ms, t, format.locale).both)}</button></li>)}
    </ul>}
  </div>;
}

// One item of the conversation.
function Item({ children, className }: { children: ReactNode; className: string }) { return <li className={className}>{children}</li>; }

function Thread({ d, t, format }: { d: Detail; t: Text; format: Format }) {
  const euro = (c?: number) => format.euro(c ?? 0);
  const time = (ms: number) => clock(ms, format.locale);
  // Each item with when it happened, so what still has to go out stands
  // among the rest by time.
  const timed: [number, ReactNode][] = [];
  for (const e of d.events) {
    const add = (node: ReactNode) => timed.push([e.at_ms, node]);
    const by = e.actor === 'user' ? t.youSent : t.aiFor;
    switch (e.kind) {
      case 'message_in': add(<Item key={e.id} className="neg-msg is-in">{e.body}<small>{time(e.at_ms)}</small></Item>); break;
      case 'bid_in': add(<Item key={e.id} className="neg-bid is-in">{t.counter} <b>{euro(e.amount_cents)}</b></Item>); break;
      case 'message_out': add(<Item key={e.id} className="neg-msg is-out"><span className="neg-by">{by}</span>{e.body}<small>{time(e.at_ms)}</small></Item>); break;
      case 'bid_out': add(<Item key={e.id} className="neg-bid is-out">{by} · {t.bid} <b>{euro(e.amount_cents)}</b></Item>); break;
      case 'bid_withdrawn': add(<Item key={e.id} className="neg-mark">{t.withdraw}</Item>); break;
      case 'reason': if (e.reason) add(<Item key={e.id} className="neg-why"><b>{t.ai}</b> · {e.reason}</Item>); break;
      case 'state': if (e.state_to && e.state_from) add(<Item key={e.id} className="neg-mark">{stateLine(e, t, euro)}</Item>); break;
      case 'answer': {
        const said = e.data?.answer ?? '';
        add(<Item key={e.id} className="neg-mark">{t.answered(t.answers[said] ?? said, t.via[e.data?.via ?? ''] ?? '')}</Item>);
        if (said === 'instruct' && e.body) add(<Item key={e.id + 'i'} className="neg-why"><b>{t.youSent}</b> · {e.body}</Item>);
        break;
      }
      case 'question_closed': if (e.reason && e.reason !== 'answered') add(<Item key={e.id} className="neg-mark">{(t.event.closed as Record<string, string>)[e.reason] ?? e.reason}</Item>); break;
      case 'idle': add(<Item key={e.id} className="neg-mark">{idleWord(e, t)}</Item>); break;
      case 'pickup': if (e.data?.at_ms) add(<Item key={e.id} className="neg-mark">{t.pickupPlanned(pickupWhen(e.data.at_ms, t, format.locale).both)}</Item>); break;
      case 'pickup_cleared': add(<Item key={e.id} className="neg-mark">{e.actor === 'user' ? t.pickupCleared : t.pickupUnconfirmed}</Item>); break;
      case 'rules': if (e.seq > 2) add(<Item key={e.id} className="neg-mark">{t.event.rules as string}</Item>); break;
      default: { const word = t.event[e.kind]; if (typeof word === 'string') add(<Item key={e.id} className="neg-mark">{word} · {time(e.at_ms)}</Item>); }
    }
  }
  // What still has to go out, or didn't: sent ones are events already.
  for (const a of d.actions.filter(a => a.status !== 'sent')) {
    const by = a.made_by === 'user' ? t.youSent : t.aiFor;
    const status = t.action[a.status] ?? a.status;
    const muted = a.status === 'cancelled' ? ' is-cancelled' : a.status === 'failed' ? ' is-failed' : '';
    timed.push([a.created_ms, a.kind === 'bid' ? <Item key={a.id} className={'neg-bid is-out is-queued' + muted}>{by} · {t.bid} <b>{euro(a.amount_cents)}</b><small>{status}</small></Item>
      : a.kind === 'message' ? <Item key={a.id} className={'neg-msg is-out is-queued' + muted}><span className="neg-by">{by} · {status}</span>{a.text}</Item>
      : <Item key={a.id} className="neg-mark">{t.withdraw} · {status}</Item>]);
  }
  timed.sort((a, b) => a[0] - b[0]);
  return <ol className="neg-chat" aria-label={d.title}>
    <Item key="start" className="neg-mark">{t.started}{d.dry_run && ` · ${t.dryRun}`}</Item>
    {timed.map(([, node]) => node)}
  </ol>;
}

// When the user drives: a message or a bid, and how it went. The field holds
// still while a send runs, and only what was sent is cleared.
function Composer({ api, d, done }: { api: API; d: Detail; done: (failure?: unknown) => void }) {
  const t = useT().negotiations;
  const [kind, setKind] = useState<'message' | 'bid'>('message');
  const [text, setText] = useState('');
  const [busy, setBusy] = useState(false);
  const key = useRef(newKey());
  const cents = parseEuro(text);
  const ok = kind === 'message' ? !!text.trim() : cents !== null;
  const send = async () => {
    if (busy) return;
    const sent = text;
    setBusy(true);
    try {
      await api(`/api/negotiations/${d.id}/${kind === 'message' ? 'messages' : 'bids'}`, 'POST', kind === 'message' ? { text: text.trim(), key: key.current } : { amount_cents: cents, key: key.current });
      setText(now => now === sent ? '' : now); key.current = newKey(); done();
    } catch (failure) { done(failure); }
    finally { setBusy(false); }
  };
  return <form className="neg-compose" onSubmit={event => { event.preventDefault(); if (ok) void send(); }}>
    <div className="neg-kind" role="radiogroup" aria-label={t.message}>
      {(['message', 'bid'] as const).map(k => <button key={k} type="button" role="radio" aria-checked={kind === k} disabled={busy} className={kind === k ? 'is-on' : undefined} onClick={() => { setKind(k); setText(''); key.current = newKey(); }}>{k === 'message' ? t.message : t.offer}</button>)}
    </div>
    <div className="neg-compose-line">
      <input value={text} readOnly={busy} inputMode={kind === 'bid' ? 'decimal' : 'text'} maxLength={2000} aria-label={kind === 'message' ? t.messageHint : t.offerHint} placeholder={kind === 'message' ? t.messageHint : t.offerHint} onChange={event => { setText(event.target.value); key.current = newKey(); }} />
      <button type="submit" className="primary" disabled={busy || !ok}>{t.send}</button>
    </div>
    <p className="neg-compose-note">{t.composeNote} {d.dry_run ? t.queuedDry : t.queuedNote}</p>
  </form>;
}

// How a negotiation the user drives went on. Done and lost end it, so they
// ask once more, as Stoppen does.
function StateMenu({ api, d, done }: { api: API; d: Detail; done: (failure?: unknown) => void }) {
  const t = useT().negotiations;
  const menu = useRef<HTMLDetailsElement>(null);
  const [price, setPrice] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [confirm, setConfirm] = useState<'done' | 'lost' | null>(null);
  const close = () => { if (menu.current) menu.current.open = false; };
  const set = async (state: string, agreed_cents = 0) => {
    if (busy) return;
    close(); setBusy(true);
    try { await api(`/api/negotiations/${d.id}/state`, 'POST', { state, agreed_cents }); setPrice(null); setConfirm(null); done(); }
    catch (failure) { done(failure); }
    finally { setBusy(false); }
  };
  const cents = parseEuro(price ?? '');
  const hasPrice = ['agreed', 'pickup_planned', 'ordered', 'paid'].includes(d.state);
  return <>
    <details className="row-menu neg-menu" ref={menu}>
      <summary aria-label={t.menu}><svg viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><circle cx="5" cy="12" r="1.8" /><circle cx="12" cy="12" r="1.8" /><circle cx="19" cy="12" r="1.8" /></svg></summary>
      <div className="row-menu-list">
        <button type="button" disabled={busy} onClick={() => { close(); setConfirm(null); setPrice(''); }}>{hasPrice ? t.otherPrice : t.setAgreed}</button>
        {d.state === 'agreed' && <><button type="button" disabled={busy} onClick={() => void set('pickup_planned')}>{t.setPickup}</button><button type="button" disabled={busy} onClick={() => void set('ordered')}>{t.setOrdered}</button></>}
        {d.state === 'ordered' && <button type="button" disabled={busy} onClick={() => void set('paid')}>{t.setPaid}</button>}
        {hasPrice && d.state !== 'ordered' && <button type="button" disabled={busy} onClick={() => { close(); setPrice(null); setConfirm('done'); }}>{t.setDone}</button>}
        <button type="button" disabled={busy} onClick={() => { close(); setPrice(null); setConfirm('lost'); }}>{t.setLost}</button>
      </div>
    </details>
    {price !== null && <form className="neg-price" onSubmit={event => { event.preventDefault(); if (cents) void set('agreed', cents); }}>
      <input autoFocus inputMode="decimal" value={price} readOnly={busy} aria-label={t.agreedPrice} placeholder={t.agreedPrice} onChange={event => setPrice(event.target.value)} />
      <button type="submit" className="primary" disabled={busy || !cents}>{t.save}</button>
      <button type="button" className="secondary" disabled={busy} onClick={() => setPrice(null)}>{t.cancel}</button>
    </form>}
    {confirm && <div className="neg-confirm" role="alertdialog" aria-label={confirm === 'done' ? t.setDone : t.setLost}><p>{confirm === 'done' ? t.doneConfirm : t.lostConfirm}</p>
      <div className="neg-buttons"><button type="button" className="primary" disabled={busy} onClick={() => void set(confirm)}>{confirm === 'done' ? t.doneYes : t.lostYes}</button><button type="button" className="secondary" autoFocus disabled={busy} onClick={() => setConfirm(null)}>{t.cancel}</button></div>
    </div>}
  </>;
}

// Narrow: one column, where the page scrolls instead of the conversation.
const narrow = () => typeof window.matchMedia === 'function' && window.matchMedia('(max-width: 1099px)').matches;

function Conversation({ api, id, online, back, changed }: { api: API; id: string; online: boolean; back: () => void; changed: () => void }) {
  const { negotiations: t, common } = useT(), format = useFormat();
  const [d, setD] = useState<Detail | null>(null);
  const [gone, setGone] = useState(false);
  const [failed, setFailed] = useState(false);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const [confirmEnd, setConfirmEnd] = useState(false);
  const [note, setNote] = useState<Note | null>(null);
  const chat = useRef<HTMLDivElement>(null);
  const head = useRef<HTMLHeadingElement>(null);
  const end = useRef<HTMLDivElement>(null);
  const pickupBox = useRef<HTMLDivElement>(null);
  // Only the newest load counts: an older reply that comes back late is dropped.
  const gen = useRef(0);
  const load = useCallback(() => {
    const mine = ++gen.current;
    api<Detail>(`/api/negotiations/${id}`).then(detail => { if (mine !== gen.current || detail.id !== id) return; setD(detail); setGone(false); setFailed(false); })
      .catch(failure => { if (mine !== gen.current) return; if (failure instanceof APIError && failure.status === 404) setGone(true); else setFailed(true); });
  }, [api, id]);
  usePoll(load, online, id);
  useEffect(() => { setD(null); setError(''); setConfirmEnd(false); setNote(null); setFailed(false); }, [id]);
  const events = d?.events.length ?? 0, actions = d?.actions.length ?? 0;
  useEffect(() => { if (chat.current) chat.current.scrollTop = chat.current.scrollHeight; }, [id, events, actions]);
  // Narrow, the list made way for the conversation: focus goes to its title,
  // and the page starts at its end, where the newest is.
  const loaded = !!d;
  useEffect(() => {
    if (!loaded || !narrow()) return;
    head.current?.focus({ preventScroll: true });
    // A planned pickup is what to see first; otherwise the newest.
    if (pickupBox.current) pickupBox.current.scrollIntoView?.({ block: 'start' });
    else end.current?.scrollIntoView?.({ block: 'end' });
  }, [loaded]);
  const after = (failure?: unknown) => { setError(failure ? problem(failure, common.somethingWrong) : ''); load(); changed(); };
  const control = async (name: string) => {
    setBusy(true);
    try { await api(`/api/negotiations/${id}/${name}`, 'POST', {}); after(); }
    catch (failure) { after(failure); }
    finally { setBusy(false); setConfirmEnd(false); }
  };
  const backButton = <button type="button" className="secondary back-link neg-back" onClick={back}><span aria-hidden="true">←</span> {t.back}</button>;
  if (gone) return <div className="neg-thread">{backButton}<p className="empty-note">{t.gone}</p></div>;
  if (!d) return <div className="neg-thread" aria-busy={!failed}>{backButton}
    {failed ? <div className="neg-failed"><p className="neg-note" role="alert">{t.loadFailed}</p><button type="button" className="secondary" onClick={load}>{t.retry}</button></div>
      : <p className="empty-note">{common.loading}</p>}
  </div>;
  const open = !finalStates.has(d.state);
  const lastSeller = [...d.events].reverse().find(e => e.kind === 'message_in' || e.kind === 'bid_in');
  return <div className="neg-thread">
    {backButton}
    <header className="neg-head">
      <div><h3 ref={head} tabIndex={-1}>{d.title}</h3><p>{[d.asking_cents !== null && t.askingPrice(format.euro(d.asking_cents)), d.product].filter(Boolean).join(' · ')} · <a href={d.url} target="_blank" rel="noreferrer">{t.open_listing}</a></p></div>
      {open && d.driver === 'user' && <StateMenu api={api} d={d} done={after} />}
    </header>
    {d.dry_run && <p className="neg-dry-note">{t.dryRunNote}</p>}
    {open && pickupOf(d) && <div ref={pickupBox}><PickupCard key={pickupOf(d)!.at_ms} api={api} n={d} online={online} done={result => { setNote(result); load(); changed(); }} /></div>}
    <div className="neg-scroll" ref={chat}>
      <Thread d={d} t={t} format={format} />
      {d.question && open && <AskCard key={d.question.id} api={api} n={d} question={d.question} max={d.rules?.price?.max_cents} sellerSaid={sellerOf(lastSeller)} done={result => { setNote(result); load(); changed(); }} />}
    </div>
    <NoteLine note={note} />
    {error && <p className="neg-note" role="alert">{error}</p>}
    {open && d.driver === 'user' && !d.paused && <Composer api={api} d={d} done={after} />}
    {open && <div className="neg-drive">
      <span className="neg-drive-who">{d.paused ? t.pausedDrive : d.driver === 'user' ? t.youDrive : t.aiDrives}</span>
      <div className="neg-buttons">
        {d.paused ? <button type="button" className="secondary" disabled={busy || !online} onClick={() => void control('resume')}>{t.resume}</button>
          : !live(d.question) && <button type="button" className="secondary neg-quiet" disabled={busy || !online} onClick={() => void control('pause')}>{t.pause}</button>}
        {d.driver === 'user' ? <button type="button" className="secondary" disabled={busy || !online} onClick={() => void control('hand-back')}>{t.handBack}</button>
          : <button type="button" className="secondary" disabled={busy || !online} onClick={() => void control('take-over')}>{t.takeOver}</button>}
        <button type="button" className="secondary neg-quiet" disabled={busy || !online} onClick={() => setConfirmEnd(true)}>{t.end}</button>
      </div>
    </div>}
    {confirmEnd && <div className="neg-confirm" role="alertdialog" aria-label={t.end}><p>{t.endConfirm}</p>
      <div className="neg-buttons"><button type="button" className="primary account-danger" disabled={busy} onClick={() => void control('cancel')}>{t.endYes}</button><button type="button" className="secondary" autoFocus onClick={() => setConfirmEnd(false)}>{t.cancel}</button></div>
    </div>}
    <div ref={end} />
  </div>;
}

// The page: the list with Lopend and Afgerond, and the conversation next to it
// (on a phone, instead of it).
export function NegotiationsPage({ api, online, selected, select, changed }: { api: API; online: boolean; selected: string | null; select: (id: string | null) => void; changed: () => void }) {
  const t = useT().negotiations;
  const [view, setView] = useState<'open' | 'finished'>('open');
  const [list, setList] = useState<List | null>(null);
  // The tab now, for a reply that comes back after a switch; and whether more
  // pages were loaded, which a poll keeps.
  const current = useRef(view);
  current.current = view;
  const extended = useRef(false);
  const gen = useRef(0);
  const [off, setOff] = useState(false);
  const [failed, setFailed] = useState(false);
  const [more, setMore] = useState(false);
  const load = useCallback(() => {
    const mine = ++gen.current;
    api<List>(`/api/negotiations?view=${view}`).then(page => {
      if (mine !== gen.current || current.current !== view) return;
      setOff(false); setFailed(false);
      setList(old => {
        if (!old || !extended.current) return page;
        const fresh = new Set(page.items.map(n => n.id));
        return { items: [...page.items, ...old.items.filter(n => !fresh.has(n.id) && !(page.next === '' || n.id > page.next))], next: old.next };
      });
    })
      .catch(failure => { if (mine !== gen.current) return; if (failure instanceof APIError && failure.status === 403) setOff(true); else setFailed(true); });
  }, [api, view]);
  usePoll(load, online, view);
  useEffect(() => { setList(null); setFailed(false); extended.current = false; }, [view]);
  // Back from a conversation, focus goes to its row again (on a phone the
  // list was hidden meanwhile).
  const opened = useRef<string | null>(null);
  useEffect(() => {
    if (selected) { opened.current = selected; return; }
    const id = opened.current;
    opened.current = null;
    if (id) document.querySelector<HTMLElement>(`.neg-row[data-neg="${id}"]`)?.focus();
  }, [selected]);
  const loadMore = async () => {
    if (!list?.next) return;
    setMore(true);
    try { const page = await api<List>(`/api/negotiations?view=${view}&before=${encodeURIComponent(list.next)}`); if (current.current !== view) return; extended.current = true; setList(old => old && { items: [...old.items, ...page.items.filter(n => !old.items.some(o => o.id === n.id))], next: page.next }); }
    catch { /* the next poll shows the first page again */ }
    finally { setMore(false); }
  };
  if (off) return <p className="empty-note">{t.buyerOff}</p>;
  return <div className={'neg-page' + (selected ? ' has-thread' : '')}>
    <section className="neg-list" aria-label={t.title}>
      <div className="neg-tabs" role="tablist">
        {(['open', 'finished'] as const).map(v => <button key={v} type="button" role="tab" aria-selected={view === v} className={view === v ? 'is-on' : undefined} onClick={() => setView(v)}>{v === 'open' ? t.open : t.finished}</button>)}
      </div>
      {!online && <p className="field-note" role="status">{t.offline}</p>}
      {!list ? failed ? <div className="neg-failed"><p className="neg-note" role="alert">{t.loadFailed}</p><button type="button" className="secondary" onClick={load}>{t.retry}</button></div>
        : <p className="empty-note" aria-busy="true">{t.loading}</p>
        : !list.items.length ? <p className="empty-note">{view === 'open' ? t.emptyOpen : t.emptyFinished}</p>
        : <ul className="neg-rows">{list.items.map(n => <Row key={n.id} n={n} selected={n.id === selected} open={select} />)}</ul>}
      {list?.next && <button type="button" className="secondary" disabled={more} onClick={() => void loadMore()}>{t.more}</button>}
      {view === 'finished' && !!list?.items.length && <p className="neg-kept">{t.kept}</p>}
    </section>
    {selected ? <Conversation key={selected} api={api} id={selected} online={online} back={() => select(null)} changed={() => { load(); changed(); }} />
      : <p className="neg-pick empty-note">{t.pick}</p>}
  </div>;
}
