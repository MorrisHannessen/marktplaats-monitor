import { useEffect, useRef, useState, type ReactNode } from 'react';
import { APIError, mailOff } from './api';
import { messages, useLang, useT, type Lang, type Messages } from './i18n';
import { useFormat } from './i18n/format';
import { LanguageSwitch } from './LanguageSwitch';
import { go, linkTo, pathIn, routes, withPrompt } from './router';
import { Brand, Lookout } from './Lookout';
import { needsReauth, ReauthBlock, useReauth } from './Reauth';
import type { API, Session } from './types';

// The pages between "Gratis starten" and the app: one question (MCP or the
// dashboard), sign-up and log-in as pages of their own, and connecting an AI
// client over MCP. Pictures are line drawings on soft tints, never real listings.

// The email typed on the log-in page, for Vergeten?. Kept in memory only, never
// in the address, so it stays out of logs and the browser history.
let typedEmail = '';
// The account whose password just changed (#16): the log-in page fills it in,
// with a note. Read once.
let changedEmail = '';
export function passwordChanged(email: string) { changedEmail = email; }
// An address to fill in on the log-in page without a note, such as the new one
// after confirming an email change (#17). Read once.
let loginEmail = '';
export function prefillLogin(email: string) { loginEmail = email; }

/* ---------- drawings ---------- */

export type DrawingName = 'console' | 'phones' | 'bike' | 'laptop' | 'watch' | 'sofa' | 'camera' | 'lamp';
const drawings: Record<DrawingName, ReactNode> = {
  console: <><path d="M19 22h26a12 12 0 0 1 11.4 15.8l-3 8.6a6 6 0 0 1-10.3 1.8L39 43H25l-4.1 5.2a6 6 0 0 1-10.3-1.8l-3-8.6A12 12 0 0 1 19 22z" /><path d="M21 30v8M17 34h8" /><circle className="ob-accent" cx="43" cy="31" r="1.8" /><circle className="ob-accent" cx="47.5" cy="36" r="1.8" /></>,
  phones: <><path d="M13 38v-6a19 19 0 0 1 38 0v6" /><rect x="9" y="36" width="11" height="17" rx="4.5" /><rect x="44" y="36" width="11" height="17" rx="4.5" /><path className="ob-accent" d="M14 41v7M50 41v7" /></>,
  bike: <><circle cx="17" cy="42" r="10" /><circle cx="47" cy="42" r="10" /><path d="M17 42l10-14 9 14zM27 28l-2-6M22 22h7M36 42l6-17 5 17M42 25l-5-2" /><path className="ob-accent" d="M42 15h11l-2 7h-7z" /></>,
  laptop: <><path d="M16 18h32a2 2 0 0 1 2 2v20H14V20a2 2 0 0 1 2-2z" /><path d="M7 44h50l-3 5H10z" /><path className="ob-accent" d="M26 29l4 4 8-8" /></>,
  watch: <><rect x="21" y="20" width="22" height="24" rx="7" /><path d="M25 20l2-8h10l2 8M25 44l2 8h10l2-8" /><path className="ob-accent" d="M32 26v6l4 3" /></>,
  sofa: <><path d="M14 34v-8a4 4 0 0 1 4-4h28a4 4 0 0 1 4 4v8" /><rect x="7" y="32" width="10" height="15" rx="4" /><rect x="47" y="32" width="10" height="15" rx="4" /><path d="M17 38h30v9H17M11 47v5M53 47v5" /><path className="ob-accent" d="M34 26h10v8H34z" /></>,
  camera: <><rect x="9" y="22" width="46" height="28" rx="5" /><path d="M23 22l3-6h12l3 6" /><circle cx="32" cy="36" r="8" /><circle className="ob-accent" cx="32" cy="36" r="3.5" /></>,
  lamp: <><path d="M23 12h18l7 18H16z" /><path d="M32 30v18M23 51h18" /><path className="ob-accent" d="M28 36l-3 5M36 36l3 5" /></>,
};
export const Drawing = ({ name }: { name: DrawingName }) => <svg className="ob-draw" viewBox="0 0 64 64" aria-hidden="true">{drawings[name]}</svg>;
type Tint = 'orange' | 'blue' | 'lilac' | 'green' | 'red' | 'sun';
const Thumb = ({ name, tint, className = '' }: { name: DrawingName; tint: Tint; className?: string }) => <span className={`ob-thumb ob-tint-${tint} ${className}`}><Drawing name={name} /></span>;

type StepIconName = 'app' | 'plug' | 'chat' | 'link';
const stepIcons: Record<StepIconName, ReactNode> = {
  app: <><rect x="4" y="6" width="24" height="17" rx="3" /><path d="M11 27h10M16 23v4" /><path className="ob-accent" d="M10 12l3 2.5-3 2.5M16 17h5" /></>,
  plug: <><path d="M11 4v6M21 4v6M8 10h16v5a8 8 0 0 1-16 0z" /><path className="ob-accent" d="M16 23v5" /></>,
  chat: <><path d="M6 7h20a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2H14l-6 5v-5H6a2 2 0 0 1-2-2V9a2 2 0 0 1 2-2z" /><path className="ob-accent" d="M10 13h12M10 17h7" /></>,
  link: <><path d="M13 19l6-6" /><path d="M14 10l2-2a5 5 0 0 1 7 7l-2 2M18 22l-2 2a5 5 0 0 1-7-7l2-2" /></>,
};

/* ---------- shared bits ---------- */

const Logo = () => <Brand className="ob-logo" {...linkTo(routes.home)} />;

// The end of the top bar: NL · EN, then the page's own link or trail.
const BarEnd = ({ children }: { children: ReactNode }) => <div className="ob-bar-end"><LanguageSwitch className="public-switch" />{children}</div>;

// Where am I: one quiet pill; finished steps are green with a tick, the current one is a black chip.
function Trail({ steps, current }: { steps: string[]; current: number }) {
  const t = useT().onboarding;
  return <ol className="ob-trail" aria-label={t.trail(current + 1, steps.length)}>
    {steps.map((step, index) => <li key={step} className={index < current ? 'is-done' : index === current ? 'is-now' : 'is-next'} aria-current={index === current ? 'step' : undefined}>
      {index < current && <span className="visually-hidden">{t.done}</span>}{step}
    </li>)}
  </ol>;
}

// Copies text to the clipboard; the button label says when it worked.
function useCopy() {
  const [copied, setCopied] = useState('');
  const timer = useRef(0);
  useEffect(() => () => window.clearTimeout(timer.current), []);
  async function copy(key: string, text: string) {
    try { await navigator.clipboard.writeText(text); }
    catch { return false; }
    setCopied(key); window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setCopied(current => current === key ? '' : current), 2400);
    return true;
  }
  return { copied, copy };
}

/* ---------- /starten ---------- */

export function StartPage({ prompt }: { prompt: string }) {
  const lang = useLang();
  const t = useT().onboarding.start, term = t.terminal, { ago } = useFormat();
  const yes = () => go(withPrompt(routes.signup, prompt, { mcp: '1' }));
  const no = () => go(withPrompt(routes.signup, prompt, { mcp: '0' }));
  const heading = useRef<HTMLHeadingElement>(null);
  useEffect(() => { heading.current?.focus({ preventScroll: true }); }, []);
  useEffect(() => {
    // 1 and 2 answer the question, like a numbered picker.
    const press = (event: KeyboardEvent) => {
      if (event.metaKey || event.ctrlKey || event.altKey || (event.target as HTMLElement | null)?.closest?.('input, textarea, select')) return;
      if (event.key === '1') yes(); else if (event.key === '2') no();
    };
    window.addEventListener('keydown', press);
    return () => window.removeEventListener('keydown', press);
  });
  return <div className="ob ob-start" lang={lang}>
    <svg className="ob-doodle ob-doodle-bike" viewBox="0 0 320 200" aria-hidden="true"><circle cx="70" cy="140" r="52" /><circle cx="250" cy="140" r="52" /><circle cx="70" cy="140" r="4" /><circle cx="250" cy="140" r="4" /><path d="M70 140 L140 72 L150 140 Z" /><path d="M225 72 C200 110 175 135 150 140" /><path d="M222 60 C195 100 170 125 148 128" /><path d="M225 70 L250 140" /><path d="M225 70 L220 46" /><path d="M204 44 C214 38 230 38 242 47" /><path d="M128 62 H158" /><path d="M140 70 L142 62" /><path className="ob-accent" d="M234 52 H276 L270 82 H240 Z" /><path className="ob-accent" d="M244 52 V82 M256 52 V82" /></svg>
    <svg className="ob-doodle ob-doodle-sofa" viewBox="0 0 300 180" aria-hidden="true"><path d="M44 110 V62 Q44 40 66 40 H234 Q256 40 256 62 V110" /><rect x="18" y="82" width="44" height="64" rx="16" /><rect x="238" y="82" width="44" height="64" rx="16" /><path d="M62 112 H238 V146 H62" /><path d="M150 46 V110" /><path d="M48 146 V162 M252 146 V162" /><path className="ob-accent" d="M164 60 H232 Q238 60 238 66 V104 H164 Z" /></svg>
    <header className="ob-bar">
      <a className="ob-pill-link" {...linkTo(routes.home)}><span aria-hidden="true">←</span> {t.back}</a>
      <Logo />
      <BarEnd><a className="ob-pill-link" {...linkTo(routes.login)}><span className="ob-muted">{t.hasAccount}</span> {t.login}</a></BarEnd>
    </header>
    <main className="ob-ask">
      <h1 ref={heading} tabIndex={-1}>{t.title[0]}<em>{t.title[1]}</em>{t.title[2]}</h1>
      <div className="ob-picks">
        <button type="button" className="ob-pick ob-pick-yes" aria-keyshortcuts="1" onClick={yes}>
          <span className="ob-term" aria-hidden="true">
            <span className="ob-lights"><i /><i /><i /></span>
            <span className="ob-line ob-k1"><b className="ob-c-or">&gt;</b> <b className="ob-c-wh">{term.ask}</b></span>
            {/* i18n-ignore: the MCP server and tool names, as the terminal shows them */}
            <span className="ob-line ob-k2"><b className="ob-c-pe">⏺ marktplaats-monitor</b> <b className="ob-c-mu">· track_product</b></span>
            <span className="ob-line ob-k3"><b className="ob-c-mu">  ⎿</b> {term.found}</span>
            <span className="ob-line ob-k4"><b className="ob-c-mu">  ⎿</b> {term.cheapest[0]}<b className="ob-c-gr">€265</b>{term.cheapest[1]}</span>
            <span className="ob-line ob-k5"><b className="ob-c-or">&gt;</b> <b className="ob-c-wh">{term.trust}</b></span>
            <span className="ob-line ob-k6"><b className="ob-c-mu">  ⎿</b> {term.risk}<b className="ob-c-gr">{term.low}</b></span>
            <span className="ob-line ob-k7"><b className="ob-c-or">&gt;</b> <i className="ob-caret" /></span>
          </span>
          <span className="ob-pick-foot"><span className="ob-pick-label"><b>{t.yes}</b></span><kbd aria-hidden="true">1</kbd></span>
        </button>
        <button type="button" className="ob-pick ob-pick-no" aria-keyshortcuts="2" onClick={no}>
          <span className="ob-dash" aria-hidden="true">
            <span className="ob-mini">
              {/* i18n-ignore-start: product names */}
              <span className="ob-mini-row is-selected"><Thumb name="console" tint="orange" /><span><b>PS5 Slim</b><small><em>{t.fresh(3)}</em> · {t.max('€300')}</small></span><strong>€265</strong></span>
              <span className="ob-mini-row"><Thumb name="bike" tint="blue" /><span><b>{t.bike}</b><small>{t.checked(ago(Date.now() - 5 * 60000))}</small></span><strong>€120</strong></span>
              <span className="ob-mini-row"><Thumb name="phones" tint="lilac" /><span><b>Sony WH-1000XM5</b><small><em>{t.fresh(1)}</em> · {t.max('€180')}</small></span><strong>€145</strong></span>
              {/* i18n-ignore-end */}
            </span>
            <span className="ob-mini ob-mini-line"><span className="ob-price-line"><em>{t.yourMax}</em><i /><u /></span></span>
          </span>
          <span className="ob-pick-foot"><span className="ob-pick-label"><b>{t.no}</b><small>{t.noHint}</small></span><kbd aria-hidden="true">2</kbd></span>
        </button>
      </div>
    </main>
  </div>;
}

/* ---------- /account-maken and /inloggen ---------- */

type Chips = Messages['onboarding']['chips'];
type Deal = [DrawingName, Tint, string, 'good' | 'new' | 'bad', (chips: Chips) => string];
const deals: Deal[] = [
  ['console', 'orange', '€265', 'good', c => c.under('€35')],
  ['laptop', 'blue', '€640', 'new', c => c.new],
  ['watch', 'red', '€95', 'bad', c => c.scam(91)],
  ['bike', 'green', '€120', 'good', c => c.sharp],
  ['phones', 'lilac', '€145', 'good', c => c.under('€35')],
  ['camera', 'sun', '€310', 'new', c => c.new],
  ['sofa', 'orange', '€180', 'good', c => c.under('€70')],
  ['lamp', 'blue', '€35', 'new', c => c.new],
  ['console', 'green', '€289', 'good', c => c.sharp],
];
// Made-up deal cards drifting past: a drawing, a price, grey lines for a title and a label.
function DealFeed({ start }: { start: number }) {
  const chips = useT().onboarding.chips;
  return <div className="ob-feed" aria-hidden="true">{[0, 1, 2].map(column => {
    const cards = [0, 1, 2].map(row => { const index = (start + column * 3 + row) % deals.length; return [index, deals[index]] as const; });
    const list = [...cards, ...cards]; // twice, so the loop has no seam
    return <div key={column} className={'ob-feed-col' + (column % 2 === (start % 2) ? '' : ' is-reverse')}>
      {list.map(([index, [drawing, tint, price, kind, label]], position) => <div key={position} className="ob-deal">
        <Thumb name={drawing} tint={tint} className="ob-deal-art" />
        <div className="ob-deal-body"><strong>{price}</strong><i style={{ width: `${60 + (index * 13) % 30}%` }} /><i style={{ width: `${34 + (index * 7) % 20}%` }} /><span className={`ob-chip is-${kind}`}>{label(chips)}</span></div>
      </div>)}
    </div>;
  })}</div>;
}

// What /api/signup answers: where the code went, or, while email is off, the
// session of the account it made at once.
type SignupAnswer = Session | { email: string };
const signedUp = (answer: SignupAnswer): answer is Session => 'authenticated' in answer && answer.authenticated === true;

// The server sends its errors in the page's language (api.ts asks for it), so they are shown as they come.
// mail is false while the server sends no email: no Vergeten?, and no word of a code.
export function AuthPage({ api, mode, prompt, mcp, mail = true, expired = false, done }: {
  api: API; mode: 'signup' | 'login'; prompt: string; mcp: string | null; mail?: boolean; expired?: boolean; done: (session: Session) => void;
}) {
  const lang = useLang();
  const { auth: t, steps: step, trail } = useT().onboarding;
  const signup = mode === 'signup';
  // After a new password: the address, filled in, and a note that says so.
  const [changed] = useState(() => signup ? '' : changedEmail);
  const [prefilled] = useState(() => signup ? '' : loginEmail);
  useEffect(() => { if (!signup) { changedEmail = ''; loginEmail = ''; } }, [signup]);
  const [email, setEmail] = useState(changed || prefilled);
  // G: the right password for a deleted account (#17). The password stays in
  // memory for this one step: restoring signs in with it again.
  const [deletedAt, setDeletedAt] = useState('');
  // Deleted less than 30 days ago (#113).
  const [restorable, setRestorable] = useState(true);
  const format = useFormat();
  const links = useT().onboarding.accountLinks;
  const [password, setPassword] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  // B: after Account maken, the address the code went to (#18).
  const [sentTo, setSentTo] = useState('');
  const heading = useRef<HTMLHeadingElement>(null);
  const restoreHeading = useRef<HTMLHeadingElement>(null);
  useEffect(() => { if (deletedAt) restoreHeading.current?.focus({ preventScroll: true }); }, [deletedAt]);
  // The page starts at its heading, on every device: no field takes the focus,
  // so a phone's keyboard doesn't open over a page nobody has read yet (#35).
  useEffect(() => { setError(''); heading.current?.focus({ preventScroll: true }); }, [mode]);
  async function submit() {
    if (busy) return;
    if (!email.trim() || !password) { setError(signup ? t.missingSignup : t.missingLogin); return; }
    if (signup && password.length < 10) { setError(t.tooShort); return; }
    setBusy(true); setError('');
    try {
      if (signup) {
        // No account yet: the email has a code, and only that makes one (#18).
        // While email is off the server makes it at once and signs it in: that
        // carries on as after the code. The answer decides, not the flag.
        const answer = await api<SignupAnswer>('/api/signup', 'POST', { email: email.trim(), password, prompt, mcp: mcp === '1' });
        if (signedUp(answer)) { done(answer); return; }
        setBusy(false); setPassword(''); setSentTo(answer.email);
        return;
      }
      done(await api<Session>('/api/login', 'POST', { username: email.trim(), password }));
    } catch (failure) {
      setBusy(false);
      if (!signup && failure instanceof APIError && failure.status === 409 && failure.body.code === 'account.deleted') {
        // An older server sends no restorable: it restores at any age.
        setRestorable(failure.body.restorable !== false); setDeletedAt(String(failure.body.deleted_at ?? '')); return;
      }
      setError(failure instanceof Error && failure.message ? failure.message : t.failed);
    }
  }
  async function restore() {
    if (busy) return;
    setBusy(true); setError('');
    try { done(await api<Session>('/api/login', 'POST', { username: email.trim(), password, restore: true })); }
    catch (failure) {
      // The 30 days ran out while this screen was open: show the note instead.
      if (failure instanceof APIError && failure.body.code === 'account.restore_expired') { setRestorable(false); setBusy(false); return; }
      setError(failure instanceof Error && failure.message ? failure.message : t.failed); setBusy(false);
    }
  }
  // Coming from the question, the trail shows where sign-up sits in the route.
  const steps = mcp === '1' ? [step.question, step.account, step.connect] : mcp === '0' ? [step.question, step.account] : null;
  const strength = Math.min(4, Math.ceil(password.length / 4));
  const panel = signup ? t.signupPanel : t.loginPanel;
  return <div className="ob ob-split" lang={lang}>
    <div className="ob-split-form">
      <header className="ob-bar">
        <Logo />
        {/* On a phone the trail doesn't fit next to the logo: "Stap 2 van 3" takes its place (style.css). */}
        <BarEnd>{signup && steps ? <><Trail steps={steps} current={1} /><p className="ob-trail-text">{trail(2, steps.length)}</p></> : <a className="ob-pill-link" {...linkTo(routes.home)}><span aria-hidden="true">←</span> {t.home}</a>}</BarEnd>
      </header>
      {sentTo ? <CodeStep api={api} email={sentTo} prompt={prompt} done={done} back={() => setSentTo('')} /> : deletedAt ? <main className="ob-form-col">
        <div className="ob-intro">
          <h1 ref={restoreHeading} tabIndex={-1}>{links.restoreTitle}</h1>
          <p>{links.restoreWhen(new Date(deletedAt).toLocaleDateString(format.locale, { day: 'numeric', month: 'long', year: 'numeric' }))}</p>
        </div>
        {error && <p role="alert" className="ob-error">{error}</p>}
        {restorable ? <>
          <button type="button" className={'ob-go' + (busy ? ' is-busy' : '')} disabled={busy} onClick={() => void restore()}>{busy ? links.restoring : links.restore}</button>
          <p className="ob-switch">{links.restoreBack}<br />{links.restoreNot}<a {...linkTo(routes.home)}>{links.restoreHome}</a></p>
        </> : <>
          <p className="ob-note">{links.restoreGone}<a {...linkTo(routes.contact)}>{links.restoreContact}</a>.</p>
          <p className="ob-switch"><a {...linkTo(routes.home)}>{links.restoreHome}</a></p>
        </>}
      </main> : <main className="ob-form-col">
        <h1 ref={heading} tabIndex={-1}>{signup ? t.signupTitle : t.loginTitle}</h1>
        {signup && prompt && <p className="ob-hunt"><Thumb name="console" tint="orange" /><span className="ob-hunt-text">{t.hunt}<b>“{prompt}”</b></span></p>}
        {!signup && changed && <p className="ob-note is-ok" role="status">{t.changed}</p>}
        {!signup && !changed && expired && <p className="ob-note" role="status">{t.expired}</p>}
        <form className="ob-form" noValidate aria-busy={busy} onSubmit={event => { event.preventDefault(); void submit(); }}>
          <fieldset disabled={busy}>
            <div className="ob-field"><label htmlFor="auth-email">{t.email}</label>
              <input id="auth-email" value={email} onChange={event => setEmail(event.target.value)} autoComplete={signup ? 'email' : 'username'} inputMode="email" autoCapitalize="none" spellCheck={false} placeholder={t.emailPlaceholder} aria-invalid={!!error || undefined} aria-describedby={error ? 'auth-error' : undefined} /></div>
            <div className="ob-field">
              <div className="ob-field-row"><label htmlFor="auth-password">{t.password}</label>{!signup && mail && <a href={pathIn(routes.forgot)} onClick={event => { typedEmail = email.trim(); linkTo(routes.forgot).onClick(event); }}>{t.forgot}</a>}</div>
              <div className="ob-password">
                <input id="auth-password" type="password" value={password} onChange={event => setPassword(event.target.value)} autoComplete={signup ? 'new-password' : 'current-password'} placeholder={signup ? t.passwordPlaceholder : undefined} aria-invalid={!!error || undefined} aria-describedby={error ? 'auth-error' : signup ? 'auth-password-hint' : undefined} />
                {signup && <span className={'ob-meter' + (password.length >= 10 ? ' is-ok' : '')} aria-hidden="true">{[1, 2, 3, 4].map(bar => <i key={bar} className={bar <= strength ? 'is-on' : undefined} />)}</span>}
              </div>
              {signup && <span id="auth-password-hint" className="visually-hidden">{t.passwordHint}</span>}
            </div>
            {error && <p id="auth-error" role="alert" className="ob-error">{error}</p>}
            <button type="submit" className={'ob-go' + (busy ? ' is-busy' : '')}>{busy ? (signup ? t.signingUp : t.loggingIn) : signup ? t.signup : t.login}</button>
            {signup && mail && <p className="ob-code-note">{t.codeNote}</p>}
          </fieldset>
        </form>
        {signup && <p className="ob-terms">{t.terms[0]}<a href={pathIn(routes.terms)} target="_blank" rel="noopener">{t.terms[1]}</a>{t.terms[2]}<a href={pathIn(routes.privacy)} target="_blank" rel="noopener">{t.terms[3]}</a>{t.terms[4]}</p>}
        <p className="ob-switch">{signup ? <>{t.haveAccount}<a {...linkTo(withPrompt(routes.login, prompt))}>{t.login}</a></> : <>{t.newHere}<a {...linkTo(withPrompt(routes.start, prompt))}>{t.startFree}</a></>}</p>
      </main>}
    </div>
    <aside className={'ob-panel' + (signup ? '' : ' is-warm')} aria-hidden="true">
      <DealFeed start={signup ? 0 : 3} />
      <div className="ob-panel-copy"><p className="ob-panel-title">{panel[0]} <span>{panel[1]}</span></p><p>{panel[2]}</p></div>
    </aside>
  </div>;
}

const RESEND_GAP = 60;
const clockOf = (seconds: number) => `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, '0')}`;
// What a sign-up error says about the sign-up itself: confirmed on another
// device, or replaced by a newer one. Then the code can't do anything more.
// Email turned off meanwhile ends it too: signing up again then makes the
// account at once.
const endOf = (failure: unknown): '' | 'done' | 'gone' => {
  const code = failure instanceof APIError ? String(failure.body.code ?? '') : '';
  return code === 'signup.done' ? 'done' : code === 'signup.gone' || code === 'mail.off' ? 'gone' : '';
};

// B: the code from the email, typed in the tab that signed up (#18). One
// input, drawn as six boxes; it sends by itself at the sixth digit, and a
// pasted "482 913" works too.
// verify and resend: a code sign-in (/api/code, #33) instead of the sign-up's
// ticket; lead is its line under the heading, which has no link to click.
function CodeStep({ api, email, prompt, done, back, verify, resend: resendCode, lead }: {
  api: API; email: string; prompt: string; done: (session: Session) => void; back: () => void;
  verify?: (code: string) => Promise<Session>; resend?: () => Promise<{ retry_after?: number }>; lead?: string;
}) {
  const { verify: t, auth } = useT().onboarding;
  const [code, setCode] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [note, setNote] = useState('');
  const [ended, setEnded] = useState<'' | 'done' | 'gone'>('');
  const [wait, setWait] = useState(RESEND_GAP);
  const heading = useRef<HTMLHeadingElement>(null);
  const input = useRef<HTMLInputElement>(null);
  useEffect(() => { heading.current?.focus({ preventScroll: true }); }, []);
  useEffect(() => {
    if (wait <= 0) return;
    const timer = window.setTimeout(() => setWait(seconds => seconds - 1), 1000);
    return () => window.clearTimeout(timer);
  }, [wait]);
  const messageOf = (failure: unknown) => failure instanceof Error && failure.message ? failure.message : auth.failed;
  async function confirm(value: string) {
    if (busy) return;
    if (value.length !== 6) { setError(t.sixDigits); input.current?.focus(); return; }
    setBusy(true); setError(''); setNote('');
    try { done(await (verify ? verify(value) : api<Session>('/api/signup/verify', 'POST', { code: value }))); }
    catch (failure) {
      setBusy(false); setCode(''); setEnded(endOf(failure)); setError(messageOf(failure));
      input.current?.focus();
    }
  }
  async function resend() {
    if (busy || wait > 0) return;
    setBusy(true); setError(''); setNote('');
    try {
      const answer = await (resendCode ? resendCode() : api<{ retry_after?: number }>('/api/signup/resend', 'POST', {}));
      setWait(answer.retry_after || RESEND_GAP); setNote(t.resent); setCode('');
    } catch (failure) {
      setEnded(endOf(failure)); setError(messageOf(failure));
      if (failure instanceof APIError && typeof failure.body.retry_after === 'number') setWait(failure.body.retry_after);
    }
    setBusy(false);
  }
  function type(value: string) {
    const digits = value.replace(/\D/g, '').slice(0, 6);
    setCode(digits); setError('');
    if (digits.length === 6) void confirm(digits);
  }
  const toLogin = () => { prefillLogin(email); go(withPrompt(routes.login, prompt)); };
  return <main className="ob-form-col">
    <div className="ob-intro">
      <h1 ref={heading} tabIndex={-1}>{t.title}</h1>
      <p>{t.sent(email)} {lead ?? t.lead}</p>
    </div>
    {note && <p className="ob-note is-ok" role="status">{note}</p>}
    {ended ? <>
      {error && <p role="alert" className="ob-error">{error}</p>}
      {ended === 'done' && !verify ? <button type="button" className="ob-go" onClick={toLogin}>{t.toLogin}</button>
        : <button type="button" className="ob-go" onClick={back}>{t.again}</button>}
    </> : <>
      <form className="ob-form" noValidate aria-busy={busy} onSubmit={event => { event.preventDefault(); void confirm(code); }}>
        <fieldset disabled={busy}>
          <div className="ob-field">
            <label htmlFor="signup-code">{t.code}</label>
            <div className={'ob-code' + (error ? ' is-invalid' : '')}>
              <input ref={input} id="signup-code" value={code} onChange={event => type(event.target.value)} inputMode="numeric" autoComplete="one-time-code" maxLength={7} spellCheck={false}
                aria-invalid={!!error || undefined} aria-describedby={error ? 'signup-code-error' : 'signup-code-works'} />
              <div className="ob-code-boxes" aria-hidden="true">{[0, 1, 2, 3, 4, 5].map(i => <span key={i} className={i === Math.min(code.length, 5) ? 'is-next' : undefined}>{code[i] ?? ''}</span>)}</div>
            </div>
          </div>
          {error && <p id="signup-code-error" role="alert" className="ob-error">{error}</p>}
          <button type="submit" className={'ob-go' + (busy ? ' is-busy' : '')}>{busy ? t.confirming : t.confirm}</button>
        </fieldset>
      </form>
      <p id="signup-code-works" className="ob-code-note">{t.works}<br />{t.spam}</p>
      <p className="ob-resend"><button type="button" className="ob-pill-link" disabled={busy || wait > 0} onClick={() => void resend()}>{t.resend}</button>{wait > 0 && <span>{t.resendIn(clockOf(wait))}</span>}</p>
    </>}
    <p className="ob-switch">{t.other}<a href={pathIn(routes.signup)} onClick={event => { event.preventDefault(); back(); }}>{t.back}</a></p>
  </main>;
}

/* ---------- A code sign-in ---------- */

// The sign-in page that Claude and ChatGPT open for their OAuth sign-in
// (/oauth/authorize, #33): only an email address, then the code from the
// mail. An address without an account gets one, without a password. The
// password sign-in is one tap away.
export function CodeSignInPage({ api, done, withPassword }: { api: API; done: (session: Session) => void; withPassword: () => void }) {
  const lang = useLang();
  const { auth, codeSignIn: t } = useT().onboarding;
  const [email, setEmail] = useState('');
  const [sentTo, setSentTo] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const heading = useRef<HTMLHeadingElement>(null);
  useEffect(() => { if (!sentTo) heading.current?.focus({ preventScroll: true }); }, [sentTo]);
  const start = (address: string) => api<{ email: string }>('/api/code/start', 'POST', { email: address, accepted_terms: true });
  async function submit() {
    if (busy) return;
    if (!email.trim()) { setError(t.missing); return; }
    setBusy(true); setError('');
    try { await start(email.trim()); setSentTo(email.trim()); }
    catch (failure) { setError(failure instanceof Error && failure.message ? failure.message : auth.failed); }
    setBusy(false);
  }
  return <div className="ob ob-split" lang={lang}>
    <div className="ob-split-form">
      <header className="ob-bar">
        <Logo />
        <BarEnd><a className="ob-pill-link" {...linkTo(routes.home)}><span aria-hidden="true">←</span> {auth.home}</a></BarEnd>
      </header>
      {sentTo ? <CodeStep api={api} email={sentTo} prompt="" done={done} back={() => setSentTo('')} lead={t.codeLead}
        verify={code => api<Session>('/api/code/verify', 'POST', { email: sentTo, code })}
        resend={() => start(sentTo).then(() => ({ retry_after: RESEND_GAP }))} /> : <main className="ob-form-col">
        <div className="ob-intro">
          <h1 ref={heading} tabIndex={-1}>{t.title}</h1>
          <p>{t.lead}</p>
        </div>
        <form className="ob-form" noValidate aria-busy={busy} onSubmit={event => { event.preventDefault(); void submit(); }}>
          <fieldset disabled={busy}>
            <div className="ob-field"><label htmlFor="code-email">{auth.email}</label>
              <input id="code-email" value={email} onChange={event => setEmail(event.target.value)} autoComplete="email" inputMode="email" autoCapitalize="none" spellCheck={false} placeholder={auth.emailPlaceholder}
                aria-invalid={!!error || undefined} aria-describedby={error ? 'code-email-error' : undefined} /></div>
            {error && <p id="code-email-error" role="alert" className="ob-error">{error}</p>}
            <button type="submit" className={'ob-go' + (busy ? ' is-busy' : '')}>{busy ? t.sending : t.send}</button>
          </fieldset>
        </form>
        <p className="ob-terms">{t.terms[0]}<a href={pathIn(routes.terms)} target="_blank" rel="noopener">{t.terms[1]}</a>{t.terms[2]}<a href={pathIn(routes.privacy)} target="_blank" rel="noopener">{t.terms[3]}</a>{t.terms[4]}</p>
        <p className="ob-switch">{t.orPassword}<button type="button" className="link-button" onClick={withPassword}>{t.withPassword}</button></p>
      </main>}
    </div>
    <aside className="ob-panel is-warm" aria-hidden="true">
      <DealFeed start={3} />
      <div className="ob-panel-copy"><p className="ob-panel-title">{t.panel[0]} <span>{t.panel[1]}</span></p><p>{t.panel[2]}</p></div>
    </aside>
  </div>;
}

/* ---------- /wachtwoord-vergeten ---------- */

// The split layout of the password pages: the form on the left, made-up deals
// and two lines on the right.
export function PasswordLayout({ back, panel, children }: { back: ReactNode; panel: [string, string]; children: ReactNode }) {
  const lang = useLang();
  return <div className="ob ob-split" lang={lang}>
    <div className="ob-split-form">
      <header className="ob-bar">
        <Logo />
        <BarEnd>{back}</BarEnd>
      </header>
      <main className="ob-form-col">{children}</main>
    </div>
    <aside className="ob-panel is-warm" aria-hidden="true">
      <DealFeed start={6} />
      <div className="ob-panel-copy"><p className="ob-panel-title">{panel[0]} <span>{panel[1]}</span></p></div>
    </aside>
  </div>;
}

// How long "Stuur opnieuw" waits after a send. The server limits it anyway.
const resendWait = 60_000;
const clock = (ms: number) => { const seconds = Math.ceil(ms / 1000); return `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, '0')}`; };

// Asks for a reset link, with the email from the log-in page filled in. The
// answer is the same whether an account exists or not, so the page never says.
// While email is off there is no form: one sentence and the contact page. A
// 503 mail.off that comes anyway shows the same, in the server's words.
export function ForgotPasswordPage({ api, mail = true }: { api: API; mail?: boolean }) {
  const { auth, forgot: t } = useT().onboarding;
  const [email, setEmail] = useState(() => typedEmail);
  const [sentTo, setSentTo] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [note, setNote] = useState('');
  const [resendAt, setResendAt] = useState(0);
  const [now, setNow] = useState(() => Date.now());
  const [refused, setRefused] = useState('');
  const off = !mail || !!refused;
  const heading = useRef<HTMLHeadingElement>(null);
  useEffect(() => { heading.current?.focus({ preventScroll: true }); }, [sentTo, off]);
  // The countdown on "Stuur opnieuw".
  useEffect(() => {
    if (resendAt <= now) return;
    const timer = window.setTimeout(() => setNow(Date.now()), Math.min(1000, resendAt - now));
    return () => window.clearTimeout(timer);
  }, [resendAt, now]);
  async function send(address: string, again: boolean) {
    if (busy) return;
    if (!address) { setError(t.missing); return; }
    setBusy(true); setError(''); setNote('');
    try {
      await api('/api/password-reset', 'POST', { email: address });
      setSentTo(address); setResendAt(Date.now() + resendWait); setNow(Date.now());
      if (again) setNote(t.resent);
    } catch (failure) {
      if (mailOff(failure)) setRefused(failure.message || t.offLead);
      else setError(failure instanceof Error && failure.message ? failure.message : auth.failed);
    }
    finally { setBusy(false); }
  }
  const back = <a className="ob-pill-link" {...linkTo(routes.login)}><span aria-hidden="true">←</span> {t.back}</a>;
  if (off) return <PasswordLayout back={back} panel={t.offPanel}>
    <div className="ob-intro">
      <h1 ref={heading} tabIndex={-1}>{t.title}</h1>
      <p>{refused || t.offLead}</p>
    </div>
    <a className="ob-go" {...linkTo(routes.contact)}>{t.contact}</a>
  </PasswordLayout>;
  if (sentTo) {
    const waiting = resendAt > now;
    return <PasswordLayout back={back} panel={t.panel}>
      <div className="ob-intro">
        <h1 ref={heading} tabIndex={-1}>{t.sentTitle}</h1>
        <p>{t.sentLead(sentTo)}</p>
      </div>
      <div className="ob-resend-group">
        <p>{t.spam}</p>
        {/* aria-disabled, not disabled: the button keeps the focus while it waits. */}
        <p className="ob-resend">
          <button type="button" className={'ob-pill-link' + (busy ? ' is-busy' : '')} aria-disabled={waiting || busy} aria-describedby={waiting ? 'resend-wait' : undefined} onClick={() => { if (!waiting && !busy) void send(sentTo, true); }}>{busy ? t.sending : t.resend}</button>
          {waiting && <span id="resend-wait" className="ob-muted">({t.resendIn(clock(resendAt - now))})</span>}
        </p>
      </div>
      <div role="status">{note && <p className="ob-note is-ok">{note}</p>}</div>
      {error && <p role="alert" className="ob-error">{error}</p>}
      <p className="ob-switch">{t.otherEmail}<a href={pathIn(routes.forgot)} onClick={event => { event.preventDefault(); setSentTo(''); setError(''); setNote(''); }}>{t.retype}</a></p>
    </PasswordLayout>;
  }
  return <PasswordLayout back={back} panel={t.panel}>
    <div className="ob-intro">
      <h1 ref={heading} tabIndex={-1}>{t.title}</h1>
      <p>{t.lead}</p>
    </div>
    <form className="ob-form" noValidate aria-busy={busy} onSubmit={event => { event.preventDefault(); void send(email.trim(), false); }}>
      <fieldset disabled={busy}>
        <div className="ob-field"><label htmlFor="forgot-email">{auth.email}</label>
          <input id="forgot-email" value={email} onChange={event => setEmail(event.target.value)} autoComplete="username" inputMode="email" autoCapitalize="none" spellCheck={false} placeholder={auth.emailPlaceholder} aria-invalid={!!error || undefined} aria-describedby={error ? 'forgot-error' : undefined} /></div>
        {error && <p id="forgot-error" role="alert" className="ob-error">{error}</p>}
        <button type="submit" className={'ob-go' + (busy ? ' is-busy' : '')}>{busy ? t.sending : t.send}</button>
      </fieldset>
    </form>
    <p className="ob-switch">{t.remember}<a {...linkTo(routes.login)}>{auth.login}</a></p>
  </PasswordLayout>;
}

/* ---------- /nieuw-wachtwoord ---------- */

// The token of the link that opened this page. It sits after # in the link, so
// it never reaches the server's logs. The page takes it out of the address bar
// at once, and keeps it in this tab's session storage, so a reload still works.
const tokenKey = 'reset-token';
let resetToken = '';
function readResetToken() {
  const match = /^#t=([0-9a-f]{64})$/.exec(window.location.hash);
  if (match) {
    resetToken = match[1];
    try { window.sessionStorage.setItem(tokenKey, resetToken); } catch { /* the token stays in memory */ }
  }
  if (window.location.hash) window.history.replaceState(window.history.state, '', window.location.pathname + window.location.search);
  if (!resetToken) { try { resetToken = window.sessionStorage.getItem(tokenKey) ?? ''; } catch { /* none kept */ } }
  return resetToken;
}
function forgetResetToken() {
  resetToken = '';
  try { window.sessionStorage.removeItem(tokenKey); } catch { /* nothing kept */ }
}

const linkGone = (failure: unknown) => failure instanceof APIError && failure.status === 410;

// Choose a new password with the link from the email. Saving ends every
// session of the account, this one too, and opens the log-in page.
export function NewPasswordPage({ api, done }: { api: API; done: (email: string) => void }) {
  const { auth, forgot, newPassword: t } = useT().onboarding;
  const [token] = useState(readResetToken);
  const [state, setState] = useState<'checking' | 'form' | 'gone'>(token ? 'checking' : 'gone');
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  // A check that failed for another reason than the link (a lockout, the network): try it again.
  const [checks, setChecks] = useState(0);
  const heading = useRef<HTMLHeadingElement>(null);
  useEffect(() => { if (state !== 'checking') heading.current?.focus({ preventScroll: true }); }, [state]);
  // The message in the page's language at the time; read through a ref, so a
  // language switch doesn't check the link again (each check counts on the server).
  const failed = useRef(auth.failed);
  failed.current = auth.failed;
  // Opening the page uses nothing: the server only says whom the link is for.
  useEffect(() => {
    if (!token) return;
    let current = true;
    api<{ email: string }>('/api/password-reset/check', 'POST', { token })
      .then(answer => { if (current) { setEmail(answer.email); setError(''); setState('form'); } })
      .catch(failure => {
        if (!current) return;
        if (linkGone(failure)) { forgetResetToken(); setState('gone'); return; }
        setError(failure instanceof Error && failure.message ? failure.message : failed.current); setState('form');
      });
    return () => { current = false; };
  }, [api, token, checks]);
  async function save() {
    if (busy) return;
    if (password.length < 10) { setError(auth.tooShort); return; }
    setBusy(true); setError('');
    try {
      const answer = await api<{ email: string }>('/api/password-reset/confirm', 'POST', { token, password });
      forgetResetToken();
      done(answer.email);
    } catch (failure) {
      setBusy(false);
      if (linkGone(failure)) { forgetResetToken(); setState('gone'); return; }
      setError(failure instanceof Error && failure.message ? failure.message : auth.failed);
    }
  }
  const back = <a className="ob-pill-link" {...linkTo(routes.login)}><span aria-hidden="true">←</span> {auth.login}</a>;
  // The right side stays as on "Wachtwoord vergeten?" (#16).
  const panel = forgot.panel;
  if (state === 'checking') return <PasswordLayout back={back} panel={panel}><p role="status" aria-busy="true">{t.checking}</p></PasswordLayout>;
  if (state === 'gone') return <PasswordLayout back={back} panel={panel}>
    <div className="ob-intro">
      <h1 ref={heading} tabIndex={-1}>{t.invalidTitle}</h1>
      <p>{t.invalidLead}</p>
    </div>
    <a className="ob-go" {...linkTo(routes.forgot)}>{t.askNew}</a>
    <p className="ob-switch"><a {...linkTo(routes.login)}>{t.backToLogin}</a></p>
  </PasswordLayout>;
  const strength = Math.min(4, Math.ceil(password.length / 4));
  return <PasswordLayout back={back} panel={panel}>
    <div className="ob-intro">
      <h1 ref={heading} tabIndex={-1}>{t.title}</h1>
      {email && <p>{t.for(email)}</p>}
    </div>
    {!email && error && <p className="ob-retry"><span role="alert" className="ob-error">{error}</span> <button type="button" className="ob-pill-link" onClick={() => { setError(''); setState('checking'); setChecks(n => n + 1); }}>{t.retry}</button></p>}
    <form className="ob-form" noValidate aria-busy={busy} onSubmit={event => { event.preventDefault(); void save(); }}>
      <fieldset disabled={busy || !email}>
        {/* For password managers: the account the new password belongs to. */}
        <input type="email" name="username" autoComplete="username" value={email} readOnly hidden />
        <div className="ob-field">
          <label htmlFor="new-password">{t.password}</label>
          <div className="ob-password">
            <input id="new-password" type="password" value={password} onChange={event => setPassword(event.target.value)} autoComplete="new-password" aria-invalid={!!error || undefined} aria-describedby={error ? 'new-password-error' : 'new-password-hint'} />
            <span className={'ob-meter' + (password.length >= 10 ? ' is-ok' : '')} aria-hidden="true">{[1, 2, 3, 4].map(bar => <i key={bar} className={bar <= strength ? 'is-on' : undefined} />)}</span>
          </div>
          <span id="new-password-hint" className="ob-hint">{t.hint}</span>
        </div>
        {email && error && <p id="new-password-error" role="alert" className="ob-error">{error}</p>}
        <button type="submit" className={'ob-go' + (busy ? ' is-busy' : '')}>{busy ? t.saving : t.save}</button>
      </fieldset>
    </form>
    <p className="ob-switch">{t.after}</p>
  </PasswordLayout>;
}

/* ---------- /koppelen ---------- */

// kind: a line or block to paste (code; shell for the terminal), a URL and
// header, or connector: Claude on claude.ai and ChatGPT take only the URL and
// sign in with OAuth, on our Toestaan page, so they need no key.
// header: a second box, for clients with separate fields for the URL and the header.
interface Client { id: string; name: string; step: string; kind: 'url' | 'code' | 'connector'; shell?: boolean; value: string; header?: string; path?: string[]; note?: string }
// How each client adds a remote MCP server with the account's key (#33).
export function mcpClients(url: string, key: string, lang: Lang = 'nl'): Client[] {
  const t = messages[lang].onboarding.connect.clients;
  const auth = `Bearer ${key}`;
  // i18n-ignore-start: app names, commands and the other apps' own menu names (they are English in those apps)
  return [
    { id: 'claude-code', name: 'Claude Code', step: t.terminal, kind: 'code', shell: true, value: `claude mcp add --transport http marktplaats-monitor ${url} --header "Authorization: ${auth}"` },
    { id: 'codex', name: 'Codex', step: t.codex, kind: 'code', value: `[mcp_servers.marktplaats-monitor]\nurl = "${url}"\nhttp_headers = { "Authorization" = "${auth}" }` },
    { id: 'cursor', name: 'Cursor', step: t.cursor, kind: 'code', value: JSON.stringify({ mcpServers: { 'marktplaats-monitor': { url, headers: { Authorization: auth } } } }), path: ['Cursor Settings', 'MCP', 'New MCP server'] },
    { id: 'vscode', name: 'VS Code', step: t.terminal, kind: 'code', shell: true, value: `code --add-mcp '${JSON.stringify({ name: 'marktplaats-monitor', type: 'http', url, headers: { Authorization: auth } })}'` },
    { id: 'claude', name: 'Claude', step: t.claude, kind: 'connector', value: url, path: ['Settings', 'Connectors', 'Add custom connector'] },
    { id: 'chatgpt', name: 'ChatGPT', step: t.chatgpt, kind: 'connector', value: url, path: ['Settings', 'Apps', 'Create app'], note: messages[lang].onboarding.connect.chatgptNote },
    { id: 'other', name: t.other, step: t.otherStep, kind: 'url', value: url, header: `Authorization: ${auth}`, path: ['Streamable HTTP'] },
  ];
  // i18n-ignore-end
}
// Which copy button of a client was used: the one of its header box.
const headerPart = ':header'; // i18n-ignore: a key, not copy
// A key as /api/account/mcp-keys lists it; key is only in the answer that made it.
export interface AgentKey { id: string; hint: string; created_at: string; last_used_at: string | null; key?: string }
// An app that signed in with OAuth, as /api/account/oauth-grants lists it.
export interface AgentApp { id: string; name: string; redirect_host: string; created_at: string; last_used_at: string | null }
const promptSigns: [string, Tint][] = [['+', 'orange'], ['€', 'green'], ['!', 'red']];

function Step({ state, icon, title, children, last = false }: { state: 'done' | 'now' | 'todo'; icon: StepIconName; title: string; children?: ReactNode; last?: boolean }) {
  const done = useT().onboarding.done;
  return <li className={`ob-step is-${state}` + (last ? ' is-last' : '')}>
    <span className="ob-mark" aria-hidden="true">
      <svg className="ob-draw" viewBox="0 0 32 32">{stepIcons[icon]}</svg>
      {state === 'done' && <svg className="ob-tick" viewBox="0 0 18 18"><path d="M5 9.5l2.6 2.5L13 6.5" /></svg>}
    </span>
    <div className="ob-step-body"><h2>{state === 'done' && <span className="visually-hidden">{done}</span>}{title}</h2>{children}</div>
  </li>;
}

// Step 2 makes the account's key and fills it into the line to paste; step 4
// turns green once an agent made its first request with it (#33).
export function ConnectPage({ api, origin = window.location.origin }: { api: API; origin?: string }) {
  const lang = useLang();
  const { onboarding: { connect: t, steps, chips }, common, reauth: r } = useT();
  const format = useFormat();
  const [made, setMade] = useState<AgentKey | null>(null);
  const [making, setMaking] = useState(false);
  const [keyError, setKeyError] = useState('');
  // A key needs proof it's the owner (#107), unless this browser just signed in.
  const reauth = useReauth(api);
  const [keyAboutReauth, setKeyAboutReauth] = useState(false);
  const [usedAt, setUsedAt] = useState('');
  // Maak je sleutel leaves the page once the key is made: focus goes to Kopieer.
  const [focusCopy, setFocusCopy] = useState(false);
  const copyButton = useRef<HTMLButtonElement>(null);
  useEffect(() => { if (focusCopy && made) { copyButton.current?.focus(); setFocusCopy(false); } }, [focusCopy, made]);
  const clients = mcpClients(`${origin}/mcp`, made?.key ?? '', lang);
  const [clientID, setClientID] = useState(clients[0].id);
  const [added, setAdded] = useState<Record<string, boolean>>({});
  const { copied, copy } = useCopy();
  const client = clients.find(item => item.id === clientID) ?? clients[0];
  const connector = client.kind === 'connector';
  const connected = !!usedAt;
  const ready = !!added[client.id] || connected;
  // When the page opened: an app that signs in after it is the one being connected.
  const [opened] = useState(() => Date.now());
  const heading = useRef<HTMLHeadingElement>(null);
  useEffect(() => { heading.current?.focus({ preventScroll: true }); }, []);
  // Once the key exists: every 3 seconds, whether an agent used it, while the
  // tab is in view, for at most 15 minutes.
  // For Claude or ChatGPT: whether an app signed in since the page opened and
  // made a request.
  useEffect(() => {
    if ((!made && !connector) || usedAt) return;
    let current = true;
    const until = Date.now() + 15 * 60_000;
    const timer = window.setInterval(() => {
      if (Date.now() > until) { window.clearInterval(timer); return; }
      if (document.hidden) return;
      const used = connector
        ? api<{ grants: AgentApp[] }>('/api/account/oauth-grants').then(answer => answer.grants.find(item => Date.parse(item.created_at) >= opened - 60_000 && item.last_used_at)?.last_used_at)
        : api<{ keys: AgentKey[] }>('/api/account/mcp-keys').then(answer => answer.keys.find(item => item.id === made?.id)?.last_used_at);
      used.then(at => { if (current && at) setUsedAt(at); }).catch(() => { /* the next round asks again */ });
    }, 3000);
    return () => { current = false; window.clearInterval(timer); };
  }, [api, made, usedAt, connector, opened]);
  async function makeKey() {
    if (making) return;
    setMaking(true); setKeyError(''); setKeyAboutReauth(false);
    try {
      await reauth.prove(reauth.state?.password ? r.missingPassword : r.missingCode);
      setMade(await api<AgentKey>('/api/account/mcp-keys', 'POST', {})); setFocusCopy(true);
    } catch (failure) {
      if (needsReauth(failure)) reauth.stale();
      setKeyAboutReauth(failure instanceof APIError && failure.body.field === 'reauth');
      setKeyError(failure instanceof Error && failure.message ? failure.message : common.somethingWrong);
    }
    setMaking(false);
  }
  async function copySetup(part = '', text = client.value) { if (await copy('setup:' + client.id + part, text)) setAdded(current => ({ ...current, [client.id]: true })); }
  const name = client.id === 'other' ? t.agent : client.name;
  const title = client.id === 'other' ? t.agentTitle : client.name;
  // On a touch screen: these apps are set up on a computer.
  const where = client.kind === 'code' ? t.onComputer : '';
  return <div className="ob ob-connect" lang={lang}>
    <header className="ob-bar">
      <Logo />
      <Trail steps={[steps.question, steps.account, steps.connect]} current={2} />
      <BarEnd><a className="ob-pill-link" {...linkTo(routes.home)}>{t.toDashboard} <span aria-hidden="true">→</span></a></BarEnd>
    </header>
    <main className="ob-connect-grid">
      <div className="ob-connect-steps">
        <h1 ref={heading} tabIndex={-1}>{t.title}</h1>
        <ol className="ob-rail">
          <Step state="done" icon="app" title={t.chooseApp}>
            <div className="ob-clients" role="radiogroup" aria-label={t.app}>
              {clients.map(item => <button key={item.id} type="button" role="radio" aria-checked={item.id === client.id} className="ob-client" onClick={() => setClientID(item.id)}>{item.name}</button>)}
            </div>
          </Step>
          <Step state={ready ? 'done' : 'now'} icon="plug" title={client.step}>
            {!made && !connector ? <div className="ob-key">
              <p className="ob-key-note">{t.keyNote}</p>
              <ReauthBlock api={api} reauth={reauth} level={3} inputId="connect-reauth" invalid={keyAboutReauth} errorId="connect-key-error" disabled={making} text={reauth.state?.password ? r.keyText : undefined} />
              {keyError && <p id="connect-key-error" role="alert" className="ob-error">{keyError}</p>}
              <button type="button" className={'ob-go ob-key-make' + (making ? ' is-busy' : '')} disabled={making} onClick={() => void makeKey()}>{making ? t.makingKey : t.makeKey}</button>
            </div> : <>
              {where && <p className="ob-touch-note">{where}</p>}
              <div className={'ob-copybox' + (client.kind === 'code' ? ' is-code' : '')}>
                <code>{client.shell && <span className="ob-prompt-sign" aria-hidden="true">$ </span>}{client.value}</code>
                <button ref={copyButton} type="button" className={'ob-copy' + (copied === 'setup:' + client.id ? ' is-copied' : '')} onClick={() => void copySetup()}>{copied === 'setup:' + client.id ? t.copied : t.copy}</button>
              </div>
              {client.header && <div className="ob-copybox ob-copybox-header">
                <code>{client.header}</code>
                <button type="button" className={'ob-copy' + (copied === 'setup:' + client.id + headerPart ? ' is-copied' : '')} onClick={() => void copySetup(headerPart, client.header)}>{copied === 'setup:' + client.id + headerPart ? t.copied : t.copy}</button>
              </div>}
              {client.path && <p className="ob-path">{client.path.map((part, index) => <span key={part}>{index > 0 && <span aria-hidden="true" className="ob-path-sep">›</span>}<span className="ob-path-part">{part}</span></span>)}</p>}
              {client.note && <p className="ob-key-note">{client.note}</p>}
              {connector && <p className="ob-key-note">{t.signInNote(client.name)}</p>}
            </>}
            <div role="status">{made && !connector && !ready && <p className="ob-key-note">{t.keyMade}</p>}</div>
          </Step>
          <Step state={connected ? 'done' : ready ? 'now' : 'todo'} icon="chat" title={t.ask(name)}>
            <ul className="ob-prompts">{t.prompts.map((text, index) => { const [sign, tint] = promptSigns[index]; return <li key={text}>
              <button type="button" className={'ob-prompt' + (copied === text ? ' is-copied' : '')} onClick={() => void copy(text, text)}>
                <span className={`ob-prompt-icon ob-tint-${tint}`} aria-hidden="true">{sign}</span><span className="ob-prompt-text">{text}</span>
                <span className="ob-prompt-copy">{copied === text ? t.copied : t.copy}</span>
              </button>
            </li>; })}</ul>
          </Step>
          <Step state={connected ? 'done' : 'todo'} icon="link" title={t.connected} last>
            <div role="status">{connected && <p className="ob-key-note">{t.connectedAt(new Date(usedAt).toLocaleTimeString(format.locale, { hour: '2-digit', minute: '2-digit' }))}</p>}</div>
          </Step>
        </ol>
      </div>
      <div className="ob-connect-preview">
        <figure className="ob-chat">
          <figcaption className="visually-hidden">{t.example(name)}</figcaption>
          <div className="ob-chat-top" aria-hidden="true"><span className="ob-lights"><i /><i /><i /></span><span>{title}</span></div>
          <div className="ob-chat-body" aria-hidden="true">
            <p className="ob-msg-user ob-k1">{t.prompts[0]}</p>
            {/* i18n-ignore-start: the app's and tool's names and places, as a chat app shows them */}
            <p className="ob-tool ob-k2"><Lookout /><b>Marktplaats Monitor</b><code>track_product</code><span className="ob-tool-ok">✓</span></p>
            <p className="ob-msg-ai ob-k3">{t.reply}</p>
            <div className="ob-results ob-k4">
              <div className="ob-result"><Thumb name="console" tint="orange" /><strong>€265</strong><span>Utrecht · 2 km</span><span className="ob-chip is-good">{chips.sharp}</span></div>
              <div className="ob-result"><Thumb name="console" tint="blue" /><strong>€279</strong><span>Nieuwegein · 9 km</span><span className="ob-chip is-new">{chips.new}</span></div>
              <div className="ob-result"><Thumb name="console" tint="red" /><strong>€190</strong><span>Zeist · 11 km</span><span className="ob-chip is-bad">{chips.scam(91)}</span></div>
            </div>
            {/* i18n-ignore-end */}
            <p className="ob-msg-ai ob-k5">{t.verdict}</p>
            <p className="ob-chat-input"><span>{t.answer}</span><b>↑</b></p>
          </div>
        </figure>
        <div className="ob-wire-strip">
          <span className="ob-end"><span className="ob-end-badge is-client" aria-hidden="true">{client.name.slice(0, 1)}</span>{title}</span>
          <span className="ob-wire"><svg viewBox="0 0 300 34" preserveAspectRatio="none" aria-hidden="true"><path d="M2 17 C 80 2, 220 32, 298 17" /></svg><span>{connected ? t.linked : t.waiting}</span></span>
          {/* i18n-ignore: the app's name */}
          <span className="ob-end">Marktplaats Monitor<span className="ob-end-badge is-us" aria-hidden="true"><Lookout /></span></span>
        </div>
      </div>
    </main>
  </div>;
}
