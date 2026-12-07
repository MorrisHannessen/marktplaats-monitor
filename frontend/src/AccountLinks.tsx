import { useEffect, useRef, useState } from 'react';
import { APIError, mailOff } from './api';
import { useT } from './i18n';
import { useFormat } from './i18n/format';
import { PasswordLayout, prefillLogin } from './Onboarding';
import { go, linkTo, routes } from './router';
import type { API, Session } from './types';

// The pages around the account page (#17): after a delete (F), and the links
// from its emails to confirm a new address (H) or change it back (I). Like the
// reset link (#16), a link's token sits after #: the page takes it out of the
// address bar at once, keeps it in this tab, and only the button uses it, so
// mail scanners that open every link can't.

// The address the delete's confirmation went to, for F. In memory only: after
// a reload the page leaves it out.
let deletedEmail = '';
export function accountDeleted(email: string) { deletedEmail = email; }

const tokens: Record<string, string> = {};
function readLinkToken(key: string) {
  const match = /^#t=([0-9a-f]{64})$/.exec(window.location.hash);
  if (match) {
    tokens[key] = match[1];
    try { window.sessionStorage.setItem(key, match[1]); } catch { /* the token stays in memory */ }
  }
  if (window.location.hash) window.history.replaceState(window.history.state, '', window.location.pathname + window.location.search);
  if (!tokens[key]) { try { tokens[key] = window.sessionStorage.getItem(key) ?? ''; } catch { /* none kept */ } }
  return tokens[key] ?? '';
}
function forgetLinkToken(key: string) {
  tokens[key] = '';
  try { window.sessionStorage.removeItem(key); } catch { /* nothing kept */ }
}

const longDate = (iso: string, locale: string) => new Date(iso).toLocaleDateString(locale, { day: 'numeric', month: 'long', year: 'numeric' });

const homeLink = (label: string) => <a className="ob-pill-link" {...linkTo(routes.home)}><span aria-hidden="true">←</span> {label}</a>;

// F: /account-verwijderd. While email is off no confirmation went out, so the
// page doesn't say one did.
export function DeletedPage({ mail = true }: { mail?: boolean }) {
  const { auth, forgot, accountLinks: t } = useT().onboarding;
  const [email] = useState(() => deletedEmail);
  const heading = useRef<HTMLHeadingElement>(null);
  useEffect(() => { heading.current?.focus({ preventScroll: true }); }, []);
  return <PasswordLayout back={homeLink(auth.home)} panel={mail ? forgot.panel : t.deletedPanel}>
    <div className="ob-intro">
      <h1 ref={heading} tabIndex={-1}>{t.deletedTitle}</h1>
      <p>{t.deletedStopped}{mail && email && <> {t.deletedSentTo(email)}</>}</p>
    </div>
    <p className="ob-switch">{t.deletedUndo}</p>
    <a className="ob-go" {...linkTo(routes.home)}>{t.home}</a>
  </PasswordLayout>;
}

type LinkState<T> = { kind: 'checking' } | { kind: 'ready'; link: T } | { kind: 'done'; email: string } | { kind: 'failed'; title: string; text: string; retry: boolean };
type LinkKind = 'confirm' | 'undo';

// The answers that end a link: used, expired or replaced (410), or its
// address taken (409). Anything else may pass, and the link is kept.
const ended = (failure: unknown) => failure instanceof APIError && (failure.status === 410 || failure.status === 409);
const messageOf = (failure: unknown, fallback: string) => failure instanceof Error && failure.message ? failure.message : fallback;

// The state a link page shares: check the link on opening, then use it.
function useLink<T>(api: API, kind: LinkKind, key: string, path: string) {
  const t = useT().onboarding.accountLinks;
  const common = useT().common;
  const [token] = useState(() => readLinkToken(key));
  const gone = (): LinkState<T> => ({ kind: 'failed', title: t.goneTitle, text: kind === 'undo' ? t.goneUndo : t.goneChange, retry: false });
  const [state, setState] = useState<LinkState<T>>(() => token ? { kind: 'checking' } : gone());
  const [checks, setChecks] = useState(0);
  // The texts at the time, through a ref, so a language switch doesn't check
  // the link again: each check counts on the server.
  const texts = useRef({ t, common });
  texts.current = { t, common };
  // The page for an error: a link that ended says what to do now, in the
  // page's own words; another error may pass, so it offers to try again.
  const fail = (failure: unknown): LinkState<T> => {
    const { t, common } = texts.current;
    if (failure instanceof APIError && failure.status === 410) { forgetLinkToken(key); return { kind: 'failed', title: t.goneTitle, text: kind === 'undo' ? t.goneUndo : t.goneChange, retry: false }; }
    if (failure instanceof APIError && failure.status === 409) { forgetLinkToken(key); return { kind: 'failed', title: t.takenTitle, text: kind === 'undo' ? t.takenUndo : t.takenChange, retry: false }; }
    return { kind: 'failed', title: t.checkFailedTitle, text: messageOf(failure, common.somethingWrong), retry: true };
  };
  useEffect(() => {
    if (!token) return;
    let current = true;
    api<T>(path + '/check', 'POST', { token })
      .then(link => { if (current) setState({ kind: 'ready', link }); })
      .catch(failure => { if (current) setState(fail(failure)); });
    return () => { current = false; };
    // fail reads its texts through a ref; checks starts a new check.
  }, [api, token, path, checks]);
  const retry = () => { setState({ kind: 'checking' }); setChecks(n => n + 1); };
  // Using the link: an error that doesn't end it stays next to the button.
  const [actionError, setActionError] = useState('');
  async function use(run: () => Promise<void>) {
    setActionError('');
    try { await run(); }
    catch (failure) {
      if (ended(failure)) setState(fail(failure));
      else setActionError(messageOf(failure, texts.current.common.somethingWrong));
    }
  }
  return { token, state, setState, retry, use, actionError, forget: () => forgetLinkToken(key) };
}

function LinkFailed({ page, title, text, retry, onRetry }: { page: LinkKind; title: string; text: string; retry: boolean; onRetry: () => void }) {
  const t = useT().onboarding.accountLinks;
  const heading = useRef<HTMLHeadingElement>(null);
  useEffect(() => { heading.current?.focus({ preventScroll: true }); }, [title]);
  return <>
    <div className="ob-intro">
      <h1 ref={heading} tabIndex={-1}>{title}</h1>
      {text && <p>{text}</p>}
    </div>
    {/* Whoever lost the account to an email change can't open its page: they get the contact page. */}
    {retry ? <button type="button" className="ob-go" onClick={onRetry}>{t.retry}</button>
      : page === 'undo' ? <a className="ob-go" {...linkTo(routes.contact)}>{t.contact}</a>
        : <a className="ob-go" {...linkTo(routes.account)}>{t.toAccount}</a>}
  </>;
}

// C and D: /account-bevestigen, the link in the sign-up email (#18). In the
// browser that signed up one click is enough; in another one it also asks for
// the password chosen at sign-up. done carries on as after the code.
type SignupLink = { email: string; same_browser: boolean };
export function ConfirmAccountPage({ api, done }: { api: API; done: (session: Session) => void }) {
  const { auth, forgot, confirmAccount: t } = useT().onboarding;
  const common = useT().common;
  const key = 'confirm-account-token';
  const [token] = useState(() => readLinkToken(key));
  type State = { kind: 'checking' } | { kind: 'ready'; link: SignupLink } | { kind: 'failed'; title: string; text: string; retry: boolean; login: boolean };
  const goneState = (text = t.goneText): State => ({ kind: 'failed', title: t.goneTitle, text, retry: false, login: false });
  const [state, setState] = useState<State>(() => token ? { kind: 'checking' } : goneState());
  const [checks, setChecks] = useState(0);
  const [password, setPassword] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const heading = useRef<HTMLHeadingElement>(null);
  useEffect(() => { if (state.kind !== 'checking') heading.current?.focus({ preventScroll: true }); }, [state.kind]);
  // The texts at the time, through a ref: a language switch mustn't check the
  // link again, since each check counts on the server.
  const texts = useRef({ t, common });
  texts.current = { t, common };
  const fail = (failure: unknown): State | null => {
    const { t, common } = texts.current;
    if (failure instanceof APIError && failure.status === 410) { forgetLinkToken(key); return { kind: 'failed', title: t.goneTitle, text: t.goneText, retry: false, login: false }; }
    if (failure instanceof APIError && failure.status === 409) { forgetLinkToken(key); return { kind: 'failed', title: t.takenTitle, text: messageOf(failure, ''), retry: false, login: true }; }
    // Email is off: trying again won't help, signing up again makes the account at once.
    if (mailOff(failure)) return { kind: 'failed', title: t.offTitle, text: messageOf(failure, ''), retry: false, login: false };
    return failure instanceof APIError && failure.status === 403 ? null : { kind: 'failed', title: t.checkFailed, text: messageOf(failure, common.somethingWrong), retry: true, login: false };
  };
  // Opening the page uses nothing: the server only says whom the link is for.
  useEffect(() => {
    if (!token) return;
    let current = true;
    api<SignupLink>('/api/signup/link/check', 'POST', { token })
      .then(link => { if (current) setState({ kind: 'ready', link }); })
      .catch(failure => { if (current) setState(fail(failure) ?? goneState()); });
    return () => { current = false; };
    // fail reads its texts through a ref; checks starts a new check.
  }, [api, token, checks]);
  async function confirm(link: SignupLink) {
    if (busy) return;
    if (!link.same_browser && !password) { setError(t.askPassword); return; }
    setBusy(true); setError('');
    try {
      const session = await api<Session>('/api/signup/link/confirm', 'POST', link.same_browser ? { token } : { token, password });
      forgetLinkToken(key);
      done(session);
    } catch (failure) {
      setBusy(false);
      const next = fail(failure);
      if (next?.kind === 'failed' && !next.retry) setState(next);
      else setError(messageOf(failure, texts.current.common.somethingWrong));
    }
  }
  const back = homeLink(auth.home);
  if (state.kind === 'checking') return <PasswordLayout back={back} panel={forgot.panel}><p role="status" aria-busy="true">{t.checking}</p></PasswordLayout>;
  if (state.kind === 'failed') return <PasswordLayout back={back} panel={forgot.panel}>
    <div className="ob-intro">
      <h1 ref={heading} tabIndex={-1}>{state.title}</h1>
      {state.text && <p>{state.text}</p>}
    </div>
    {state.retry ? <button type="button" className="ob-go" onClick={() => { setState({ kind: 'checking' }); setChecks(n => n + 1); }}>{t.retry}</button>
      : state.login ? <a className="ob-go" {...linkTo(routes.login)}>{t.toLogin}</a>
        : <a className="ob-go" {...linkTo(routes.signup)}>{t.signup}</a>}
  </PasswordLayout>;
  const link = state.link;
  return <PasswordLayout back={back} panel={forgot.panel}>
    <div className="ob-intro">
      <h1 ref={heading} tabIndex={-1}>{t.title}</h1>
      <p>{t.for(link.email)}{!link.same_browser && <> {t.askPassword}</>}</p>
    </div>
    <form className="ob-form" noValidate aria-busy={busy} onSubmit={event => { event.preventDefault(); void confirm(link); }}>
      <fieldset disabled={busy}>
        {!link.same_browser && <>
          {/* For password managers: the account the password belongs to. */}
          <input type="email" name="username" autoComplete="username" value={link.email} readOnly hidden />
          <div className="ob-field">
            <label htmlFor="confirm-account-password">{t.password}</label>
            <input id="confirm-account-password" type="password" value={password} onChange={event => setPassword(event.target.value)} autoComplete="current-password"
              aria-invalid={!!error || undefined} aria-describedby={error ? 'confirm-account-error' : undefined} />
          </div>
        </>}
        {error && <p id="confirm-account-error" role="alert" className="ob-error">{error}</p>}
        <button type="submit" className={'ob-go' + (busy ? ' is-busy' : '')}>{busy ? t.confirming : t.confirm}</button>
      </fieldset>
    </form>
    <p className="ob-switch">{t.notYou}</p>
  </PasswordLayout>;
}

const actionAlert = (text: string) => text ? <p role="alert" className="field-error">{text}</p> : null;

// H: /e-mail-bevestigen. Signed in or not: the token proves the new inbox, and
// the password was checked when the change was asked for. confirmed fetches
// the session again; signedInAs is the address of the account signed in here,
// which may be another than the link's.
export function ConfirmEmailPage({ api, signedInAs, confirmed }: { api: API; signedInAs: string | null; confirmed: () => Promise<void> }) {
  const { auth, forgot, accountLinks: t } = useT().onboarding;
  const { token, state, setState, retry, use, actionError, forget } = useLink<{ from: string; to: string }>(api, 'confirm', 'confirm-email-token', '/api/email-change');
  const [busy, setBusy] = useState(false);
  const heading = useRef<HTMLHeadingElement>(null);
  useEffect(() => { if (state.kind === 'ready' || state.kind === 'done') heading.current?.focus({ preventScroll: true }); }, [state.kind]);
  async function confirm() {
    if (busy) return;
    setBusy(true);
    await use(async () => {
      const answer = await api<{ email: string }>('/api/email-change/confirm', 'POST', { token });
      forget(); await confirmed(); setState({ kind: 'done', email: answer.email });
    });
    setBusy(false);
  }
  const mine = state.kind === 'done' && signedInAs !== null && signedInAs.toLowerCase() === state.email.toLowerCase();
  return <PasswordLayout back={homeLink(auth.home)} panel={forgot.panel}>
    {state.kind === 'checking' && <p role="status" aria-busy="true">{t.checking}</p>}
    {state.kind === 'failed' && <LinkFailed page="confirm" {...state} onRetry={retry} />}
    {state.kind === 'ready' && <>
      <div className="ob-intro">
        <h1 ref={heading} tabIndex={-1}>{t.confirmTitle}</h1>
        <p>{t.confirmMove(state.link.from, state.link.to)}</p>
      </div>
      {actionAlert(actionError)}
      <button type="button" className={'ob-go' + (busy ? ' is-busy' : '')} disabled={busy} onClick={() => void confirm()}>{busy ? t.confirming : t.confirm}</button>
      <p className="ob-switch">{t.confirmNotAsked}</p>
    </>}
    {state.kind === 'done' && <>
      <div className="ob-intro">
        <h1 ref={heading} tabIndex={-1}>{t.confirmedTitle}</h1>
        <p>{t.confirmedText(state.email)}</p>
      </div>
      {mine ? <a className="ob-go" {...linkTo(routes.account)}>{t.toAccount}</a>
        : <a className="ob-go" {...linkTo(routes.login)} onClick={event => { prefillLogin(state.email); linkTo(routes.login).onClick(event); }}>{t.login}</a>}
    </>}
  </PasswordLayout>;
}

// I: /e-mail-terugzetten. Changing it back ends every session; a normal
// account then chooses a new password with a fresh reset link, an admin on the
// server.
export function UndoEmailPage({ api, undone }: { api: API; undone: () => void }) {
  const { auth, forgot, accountLinks: t } = useT().onboarding;
  const format = useFormat();
  const { token, state, setState, retry, use, actionError, forget } = useLink<{ from: string; to: string; created_at: string }>(api, 'undo', 'undo-email-token', '/api/email-change/undo');
  const [busy, setBusy] = useState(false);
  const heading = useRef<HTMLHeadingElement>(null);
  useEffect(() => { if (state.kind === 'ready' || state.kind === 'done') heading.current?.focus({ preventScroll: true }); }, [state.kind]);
  async function undo() {
    if (busy) return;
    setBusy(true);
    let leaving = false;
    await use(async () => {
      const answer = await api<{ email: string; reset_token?: string }>('/api/email-change/undo', 'POST', { token });
      forget(); undone();
      if (answer.reset_token) { leaving = true; go(`${routes.newPassword}#t=${answer.reset_token}`, true); return; }
      setState({ kind: 'done', email: answer.email });
    });
    if (!leaving) setBusy(false);
  }
  return <PasswordLayout back={homeLink(auth.home)} panel={forgot.panel}>
    {state.kind === 'checking' && <p role="status" aria-busy="true">{t.checking}</p>}
    {state.kind === 'failed' && <LinkFailed page="undo" {...state} onRetry={retry} />}
    {state.kind === 'ready' && <>
      <div className="ob-intro">
        <h1 ref={heading} tabIndex={-1}>{t.undoTitle}</h1>
        <p>{t.undoChanged(longDate(state.link.created_at, format.locale), state.link.from)}</p>
        <p>{t.undoNotYou}</p>
      </div>
      {actionAlert(actionError)}
      <button type="button" className={'ob-go' + (busy ? ' is-busy' : '')} disabled={busy} onClick={() => void undo()}>{busy ? t.undoing : t.undo}</button>
      <p className="ob-switch">{t.undoWasYou}</p>
    </>}
    {state.kind === 'done' && <div className="ob-intro">
      <h1 ref={heading} tabIndex={-1}>{t.undoneTitle}</h1>
      <p>{t.undoneAdmin(state.email)}</p>
    </div>}
  </PasswordLayout>;
}
