import { Fragment, useEffect, useRef, useState, type ReactNode, type RefObject } from 'react';
import { APIError, mailOff } from './api';
import { useT } from './i18n';
import { useFormat } from './i18n/format';
import type { AgentApp, AgentKey } from './Onboarding';
import { needsReauth, ReauthBlock, useReauth } from './Reauth';
import { go, routes } from './router';
import { useTitle } from './Site';
import type { Account, API } from './types';
import { BuyerCard } from './BuyRules';

// The account page (/account, #17): cards, and each Wijzigen opens its form
// inside the card. E-mailadres and Wachtwoord open one at a time; the
// Koopregels card (admins, #76) and the alert e-mail and agent cards keep their
// own forms. A half-filled form counts as unsaved,
// so leaving asks first, like the editor. Deleting goes through a dialog that
// starts on Annuleren.

type Form = 'email' | 'password' | null;
// Which card an error or a message belongs to.
type Card = 'email' | 'password' | 'sessions';
// Where focus goes after an action removed or disabled the focused control:
// a card's Wijzigen button, Opnieuw sturen, or the sessions card's heading.
type Focus = 'email' | 'password' | 'resend' | 'sessions';
interface PendingEmail { email: string; expires_at: string }
// password_set is false for an account made with a code (#33): it has no
// password of its own yet. An older server doesn't say: it has one.
export interface AccountDetails { email: string; role: 'admin' | 'user'; created_at: string; other_sessions: number; pending_email: PendingEmail | null; password_set?: boolean }

// A wrong password, or the lockout after too many: the password field's error.
const aboutPassword = (failure: unknown) => failure instanceof APIError && (failure.body.code === 'account.wrong_password' || failure.status === 429 && failure.body.code === 'web.signin_limit');
const empty = { email: '', current: '', next: '' };

// mail is false while the server sends no email: a new address can't get its
// link, so the email card has no Wijzigen and no Opnieuw sturen, only a quiet
// line; an address that waits can still be withdrawn. A 503 mail.off that
// comes anyway shows in the card, in the server's words.
export function AccountPage({ api, account, admin, mail = true, heading, setDirty, roleLost = () => {}, deleted, telegram, signOut, signOutOff = false, connections }: {
  api: API; account: Account; admin: boolean; mail?: boolean; heading: RefObject<HTMLHeadingElement | null>;
  setDirty: (dirty: boolean) => void;
  // The server said the account is no admin any more: the session looks again.
  roleLost?: () => void;
  // Your own Telegram chat, while the bot is set up; and Uitloggen, when signing in is on.
  // signOutOff: busy, or a half-filled form that signing out would lose (as in the account menu).
  telegram?: ReactNode; signOut?: () => void; signOutOff?: boolean;
  // An admin's Koppelingen: the shared connections, one row each.
  connections?: ReactNode;
  // After a delete: the address the confirmation went to.
  deleted: (email: string) => void;
}) {
  const { account: t, app, common, reauth: r } = useT();
  const format = useFormat();
  useTitle(t.title);
  // A first password needs proof it's the owner (#107).
  const reauth = useReauth(api);
  const [details, setDetails] = useState<AccountDetails | null>(null);
  const [loadError, setLoadError] = useState('');
  const [open, setOpen] = useState<Form>(null);
  const [values, setValues] = useState(empty);
  const [busy, setBusy] = useState(false);
  // field is the input the error is about: it gets aria-invalid and focus.
  const [error, setError] = useState<{ card: Card; text: string; field?: string } | null>(null);
  const [note, setNote] = useState<{ card: Card; text: string } | null>(null);
  const [focus, setFocus] = useState<Focus | null>(null);
  const [keysVersion, setKeysVersion] = useState(0);
  const changeEmail = useRef<HTMLButtonElement>(null);
  // Without Wijzigen (email off), focus for the email card goes to its heading.
  const emailTitle = useRef<HTMLHeadingElement>(null);
  const changePassword = useRef<HTMLButtonElement>(null);
  const resend = useRef<HTMLButtonElement>(null);
  const sessionsTitle = useRef<HTMLHeadingElement>(null);
  const typed = open !== null && Object.values(values).some(Boolean);
  // An admin's Koopregels card (#76) has its own half-filled form: either is unsaved.
  const [buyerTyped, setBuyerTyped] = useState(false);
  useEffect(() => { setDirty(typed || buyerTyped && admin); }, [typed, buyerTyped, admin, setDirty]);
  // Gone another way (Back), nothing is unsaved any more.
  useEffect(() => () => setDirty(false), [setDirty]);
  useEffect(() => {
    let current = true;
    const load = () => api<AccountDetails>('/api/account').then(answer => { if (current) { setDetails(answer); setLoadError(''); } });
    load().catch(failure => { if (current) setLoadError(failure instanceof Error && failure.message ? failure.message : common.somethingWrong); });
    // Another tab may have confirmed or withdrawn the address that waits.
    const again = () => { load().catch(() => { /* the page keeps what it shows */ }); };
    window.addEventListener('focus', again);
    return () => { current = false; window.removeEventListener('focus', again); };
  }, [api, common.somethingWrong]);
  // Focus goes back once its control is on the page again.
  useEffect(() => {
    if (!focus) return;
    (focus === 'email' ? changeEmail.current ?? emailTitle.current : ({ password: changePassword, resend, sessions: sessionsTitle })[focus].current)?.focus();
    setFocus(null);
  }, [focus]);
  // An error's field gets focus, once its fieldset is enabled again.
  useEffect(() => { if (error?.field && !busy) document.getElementById(error.field)?.focus(); }, [error, busy]);
  const field = (name: keyof typeof values, id: string, hint?: string) => ({
    id, value: values[name],
    onChange: (event: { target: { value: string } }) => setValues(current => ({ ...current, [name]: event.target.value })),
    'aria-invalid': error?.field === id || undefined,
    'aria-describedby': [error?.field === id ? `account-${error.card}-error` : '', hint ?? ''].filter(Boolean).join(' ') || undefined,
  });
  const close = () => { if (open) setFocus(open); setOpen(null); setValues(empty); reauth.setSecret(''); setError(null); };
  const toggle = (form: Form) => { setValues(empty); reauth.setSecret(''); setError(null); setNote(null); setOpen(form); };
  // Runs an action of a card: busy while it runs, its error in that card,
  // about the field fieldOf names.
  async function act(card: Card, run: () => Promise<void>, fieldOf: (failure: unknown) => string | undefined = () => undefined) {
    if (busy) return;
    setBusy(true); setError(null); setNote(null);
    try { await run(); }
    catch (failure) { setError({ card, text: failure instanceof Error && failure.message ? failure.message : common.somethingWrong, field: fieldOf(failure) }); }
    finally { setBusy(false); }
  }
  const date = (iso: string) => new Date(iso).toLocaleDateString(format.locale, { day: 'numeric', month: 'long', year: 'numeric' });
  const strength = Math.min(4, Math.ceil(values.next.length / 4));
  const errorIn = (card: Card) => error?.card === card ? <p id={`account-${card}-error`} role="alert" className="field-error">{error.text}</p> : null;
  // Always on the page, so a screen reader hears the message when it comes.
  const noteIn = (card: Card) => <div role="status">{note?.card === card && <p className="ob-note is-ok account-note">{note.text}</p>}</div>;

  async function sendEmail() {
    if (!values.email.trim() || !values.current) { setError({ card: 'email', text: t.email.missing, field: values.email.trim() ? 'account-email-password' : 'account-new-email' }); return; }
    await act('email', async () => {
      const answer = await api<{ pending_email: PendingEmail }>('/api/account/email', 'POST', { email: values.email.trim(), password: values.current });
      setDetails(current => current && { ...current, pending_email: answer.pending_email });
      close(); setNote({ card: 'email', text: t.email.sent(answer.pending_email.email) });
    }, failure => aboutPassword(failure) ? 'account-email-password' : mailOff(failure) ? undefined : 'account-new-email');
  }
  async function savePassword() {
    if (!values.current || !values.next) { setError({ card: 'password', text: t.password.missing, field: values.current ? 'account-new-password' : 'account-current-password' }); return; }
    if (values.next.length < 10 || values.next === values.current) { setError({ card: 'password', text: t.password.tooShort, field: 'account-new-password' }); return; }
    await act('password', async () => {
      await api('/api/account/password', 'POST', { current: values.current, password: values.next });
      setDetails(current => current && { ...current, other_sessions: 0 });
      // The new password revoked the keys of AI agents too.
      setKeysVersion(version => version + 1);
      close(); setNote({ card: 'password', text: t.password.saved });
    }, failure => aboutPassword(failure) ? 'account-current-password' : 'account-new-password');
  }
  // A first password: no current one to type, and nothing else ends. It
  // needs a code from the mail first, unless this browser just signed in.
  async function saveFirstPassword() {
    if (values.next.length < 10) { setError({ card: 'password', text: t.password.tooShort, field: 'account-new-password' }); return; }
    await act('password', async () => {
      try {
        await reauth.prove(r.missingCode);
        await api('/api/account/password/first', 'POST', { password: values.next });
      } catch (failure) {
        if (needsReauth(failure)) reauth.stale();
        throw failure;
      }
      setDetails(current => current && { ...current, password_set: true });
      close(); setNote({ card: 'password', text: t.password.firstSaved });
    }, failure => failure instanceof APIError && (failure.body.field === 'reauth' || needsReauth(failure)) ? 'account-reauth' : 'account-new-password');
  }
  const noPassword = details?.password_set === false;
  const pending = details?.pending_email ?? null;
  const others = details?.other_sessions ?? 0;
  return <>
    <div className="page-heading"><div>
      <p className="context-label">{t.context}</p>
      <h2 id="page-title" ref={heading} tabIndex={-1}>{t.title}</h2>
      <p className="muted">{t.subtitle}{details && <> {t.since(date(details.created_at))}</>}{admin && <> {t.role(app.adminRole)}.</>}</p>
    </div></div>
    {loadError && <p role="alert" className="field-error">{loadError}</p>}
    {!details && !loadError && <p role="status" className="field-note">{t.loading}</p>}
    <div className="account-cards" aria-busy={busy}>
      <section className="account-card" aria-labelledby="account-email-title">
        <div className="account-card-head">
          <div><h3 id="account-email-title" ref={emailTitle} tabIndex={mail ? undefined : -1}>{t.email.title}</h3><p>{open === 'email' ? t.email.now(account.email) : account.email}</p>
            {!mail && open !== 'email' && <p className="account-later">{t.email.later}</p>}
            {mail && noPassword && <p className="account-later">{t.email.needsPassword}</p>}</div>
          {mail && open !== 'email' && !noPassword && <button ref={changeEmail} type="button" className="secondary" disabled={busy} onClick={() => toggle('email')}>{t.change}</button>}
        </div>
        {open === 'email' && <form className="account-form" noValidate onSubmit={event => { event.preventDefault(); void sendEmail(); }}>
          <fieldset disabled={busy}>
            {/* For password managers: whose password this is, not the new address. */}
            <input type="email" hidden name="username" autoComplete="username" value={account.email} readOnly />
            <div className="field"><label htmlFor="account-new-email">{t.email.next}</label>
              <input type="email" autoComplete="email" inputMode="email" autoCapitalize="none" spellCheck={false} autoFocus {...field('email', 'account-new-email')} /></div>
            <div className="field"><label htmlFor="account-email-password">{t.email.password}</label>
              <input type="password" autoComplete="current-password" {...field('current', 'account-email-password')} /></div>
            <p className="field-note">{t.email.note}</p>
            {errorIn('email')}
            <div className="button-group"><button type="submit" className="primary">{busy ? t.email.sending : t.email.send}</button><button type="button" className="quiet-button" onClick={close}>{t.cancel}</button></div>
          </fieldset>
        </form>}
        {open !== 'email' && pending && <div className="account-pending">
          <p>{t.email.waiting(pending.email)} {t.email.until(format.time(Date.parse(pending.expires_at)))}</p>
          <p className="account-pending-actions">
            {mail && <><button ref={resend} type="button" className="link-button" disabled={busy} onClick={() => void act('email', async () => {
              try {
                const answer = await api<{ pending_email: PendingEmail }>('/api/account/email/resend', 'POST', {});
                setDetails(current => current && { ...current, pending_email: answer.pending_email }); setNote({ card: 'email', text: t.email.resent }); setFocus('resend');
              } catch (failure) {
                // Confirmed or withdrawn in another tab meanwhile: nothing waits.
                if (failure instanceof APIError && failure.status === 404) { setDetails(current => current && { ...current, pending_email: null }); setFocus('email'); }
                throw failure;
              }
            })}>{t.email.resend}</button>
            <span aria-hidden="true"> · </span></>}
            <button type="button" className="link-button" disabled={busy} onClick={() => void act('email', async () => {
              await api('/api/account/email/cancel', 'POST', {});
              setDetails(current => current && { ...current, pending_email: null }); setNote({ card: 'email', text: t.email.withdrawn }); setFocus('email');
            })}>{t.email.withdraw}</button>
          </p>
        </div>}
        {open !== 'email' && errorIn('email')}
        {noteIn('email')}
      </section>
      <section className="account-card" aria-labelledby="account-password-title">
        <div className="account-card-head">
          <div><h3 id="account-password-title">{t.password.title}</h3>{open !== 'password' && <p>{noPassword ? t.password.notSet : t.password.text}</p>}</div>
          {open !== 'password' && <button ref={changePassword} type="button" className={noPassword ? 'primary' : 'secondary'} disabled={busy} onClick={() => toggle('password')}>{noPassword ? t.password.set : t.change}</button>}
        </div>
        {open === 'password' && noPassword && <form className="account-form" noValidate onSubmit={event => { event.preventDefault(); void saveFirstPassword(); }}>
          <fieldset disabled={busy}>
            <input type="email" hidden name="username" autoComplete="username" value={account.email} readOnly />
            <ReauthBlock api={api} reauth={reauth} inputId="account-reauth" invalid={error?.card === 'password' && error.field === 'account-reauth'} errorId="account-password-error" />
            <div className="field"><label htmlFor="account-new-password">{t.password.choose}</label>
              <div className="ob-password">
                <input type="password" autoComplete="new-password" autoFocus {...field('next', 'account-new-password', 'account-password-hint')} />
                <span className={'ob-meter' + (values.next.length >= 10 ? ' is-ok' : '')} aria-hidden="true">{[1, 2, 3, 4].map(bar => <i key={bar} className={bar <= strength ? 'is-on' : undefined} />)}</span>
              </div>
              <span id="account-password-hint" className="field-note">{t.password.hint}</span></div>
            {errorIn('password')}
            <div className="button-group"><button type="submit" className="primary">{busy ? t.password.saving : t.password.save}</button><button type="button" className="quiet-button" onClick={close}>{t.cancel}</button></div>
            <p className="field-note">{t.password.firstAfter}</p>
          </fieldset>
        </form>}
        {open === 'password' && !noPassword && <form className="account-form" noValidate onSubmit={event => { event.preventDefault(); void savePassword(); }}>
          <fieldset disabled={busy}>
            {/* For password managers: whose password this is. */}
            <input type="email" hidden name="username" autoComplete="username" value={account.email} readOnly />
            <div className="field"><label htmlFor="account-current-password">{t.password.current}</label>
              <input type="password" autoComplete="current-password" autoFocus {...field('current', 'account-current-password')} /></div>
            <div className="field"><label htmlFor="account-new-password">{t.password.next}</label>
              <div className="ob-password">
                <input type="password" autoComplete="new-password" {...field('next', 'account-new-password', 'account-password-hint')} />
                <span className={'ob-meter' + (values.next.length >= 10 ? ' is-ok' : '')} aria-hidden="true">{[1, 2, 3, 4].map(bar => <i key={bar} className={bar <= strength ? 'is-on' : undefined} />)}</span>
              </div>
              <span id="account-password-hint" className="field-note">{t.password.hint}</span></div>
            {errorIn('password')}
            <div className="button-group"><button type="submit" className="primary">{busy ? t.password.saving : t.password.save}</button><button type="button" className="quiet-button" onClick={close}>{t.cancel}</button></div>
            <p className="field-note">{t.password.after}</p>
          </fieldset>
        </form>}
        {noteIn('password')}
      </section>
      {telegram && <section className="account-card" aria-labelledby="account-telegram-title">
        <div className="account-card-head">
          <div><h3 id="account-telegram-title">{t.telegram.title}</h3><p>{t.telegram.text}</p></div>
          <Fragment key={keysVersion}>{telegram}</Fragment>
        </div>
      </section>}
      <AlertEmail api={api} email={account.email} mail={mail} />
      <section className="account-card" aria-labelledby="account-sessions-title">
        <div className="account-card-head">
          <div><h3 id="account-sessions-title" ref={sessionsTitle} tabIndex={-1}>{t.sessions.title}</h3>
            {details && <p>{others ? <>{t.sessions.others(others)} {t.sessions.othersAction(others)}</> : <>{t.sessions.only} {t.sessions.onlyAction}</>}</p>}</div>
          {/* Also with no other browser: a copy of this cookie doesn't count as one, and keys, apps and Telegram end too (#107). */}
          <button type="button" className="secondary" disabled={!details || busy} onClick={() => void act('sessions', async () => {
            await api('/api/account/sessions/end-others', 'POST', {});
            // The keys, apps, Telegram and a waiting address ended too (#107).
            setKeysVersion(version => version + 1);
            // The button turns off: focus goes to the card.
            setDetails(current => current && { ...current, other_sessions: 0, pending_email: null }); setNote({ card: 'sessions', text: t.sessions.done }); setFocus('sessions');
          })}>{t.sessions.button}</button>
        </div>
        {errorIn('sessions')}
        {noteIn('sessions')}
      </section>
      <AgentKeys api={api} version={keysVersion} />
      {admin && <BuyerCard api={api} setDirty={setBuyerTyped} roleLost={roleLost} />}
      {connections && <section className="account-card account-connections" aria-labelledby="account-connections-title">
        <h3 id="account-connections-title">{t.connections}</h3>
        {connections}
      </section>}
      <section className="account-card" aria-labelledby="account-remove-title">
        <div className="account-card-head">
          <div><h3 id="account-remove-title">{t.remove.title}</h3><p>{admin ? t.remove.admin : noPassword ? t.remove.needsPassword : t.remove.text}</p></div>
          {!admin && !noPassword && <DeleteAccount api={api} email={account.email} deleted={deleted} />}
        </div>
      </section>
    </div>
    {signOut && <button type="button" className="secondary account-signout" disabled={signOutOff} onClick={signOut}>{app.signOut}</button>}
  </>;
}

// Alerts by email (#33): new deals in one email at most every ten minutes,
// next to Telegram or instead of it. Only while the server sends email.
// While the server sends no email the card only shows when it is on, so it
// can be turned off.
function AlertEmail({ api, email, mail }: { api: API; email: string; mail: boolean }) {
  const { account: { alertEmail: t }, common } = useT();
  const [on, setOn] = useState<boolean | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [note, setNote] = useState('');
  useEffect(() => {
    let current = true;
    api<{ email: boolean }>('/api/account/alerts').then(answer => { if (current) setOn(answer.email); })
      .catch(failure => { if (current) setError(failure instanceof Error && failure.message ? failure.message : common.somethingWrong); });
    return () => { current = false; };
  }, [api, common.somethingWrong]);
  async function toggle() {
    if (busy || on === null) return;
    setBusy(true); setError(''); setNote('');
    try {
      const answer = await api<{ email: boolean }>('/api/account/alerts', 'POST', { email: !on });
      setOn(answer.email); setNote(answer.email ? t.turnedOn(email) : t.turnedOff);
    } catch (failure) { setError(failure instanceof Error && failure.message ? failure.message : common.somethingWrong); }
    setBusy(false);
  }
  if (!mail && !on) return null;
  return <section className="account-card" aria-labelledby="account-alert-email-title" aria-busy={busy}>
    <div className="account-card-head">
      <div><h3 id="account-alert-email-title">{t.title}</h3><p>{!mail ? t.mailOff : on ? t.on(email) : t.off}</p></div>
      {on !== null && <button type="button" className="secondary" disabled={busy} aria-pressed={on} onClick={() => void toggle()}>{on ? t.turnOff : t.turnOn}</button>}
    </div>
    {error && <p role="alert" className="field-error">{error}</p>}
    <div role="status">{note && <p className="ob-note is-ok account-note">{note}</p>}</div>
  </section>;
}

// The keys of AI agents (#33), for every account: one row each, with
// Intrekken. A key is made on /koppelen, where it goes straight into the line
// to paste; it is shown only there, once. Below them the apps that signed in
// with OAuth, such as Claude on claude.ai, with Ontkoppelen. version goes up
// when something else on the page changed them (a new password revokes them).
function AgentKeys({ api, version }: { api: API; version: number }) {
  const { account: { agents: t }, common } = useT();
  const format = useFormat();
  const [keys, setKeys] = useState<AgentKey[] | null>(null);
  const [apps, setApps] = useState<AgentApp[] | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [note, setNote] = useState('');
  const title = useRef<HTMLHeadingElement>(null);
  useEffect(() => {
    let current = true;
    Promise.all([api<{ keys: AgentKey[] }>('/api/account/mcp-keys'), api<{ grants: AgentApp[] }>('/api/account/oauth-grants')])
      .then(([answer, linked]) => { if (current) { setKeys(answer.keys); setApps(linked.grants); } })
      .catch(failure => { if (current) setError(failure instanceof Error && failure.message ? failure.message : common.somethingWrong); });
    return () => { current = false; };
  }, [api, common.somethingWrong, version]);
  const date = (iso: string) => new Date(iso).toLocaleDateString(format.locale, { day: 'numeric', month: 'long' });
  async function revoke(key: AgentKey) {
    if (busy) return;
    setBusy(true); setError(''); setNote('');
    try {
      await api(`/api/account/mcp-keys/${key.id}/revoke`, 'POST', {});
      setKeys(current => current && current.filter(item => item.id !== key.id));
      setNote(t.revoked(key.hint));
      // The row and its button are gone: focus goes to the card.
      title.current?.focus();
    } catch (failure) { setError(failure instanceof Error && failure.message ? failure.message : common.somethingWrong); }
    setBusy(false);
  }
  async function unlink(app: AgentApp) {
    if (busy) return;
    setBusy(true); setError(''); setNote('');
    try {
      await api(`/api/account/oauth-grants/${app.id}/revoke`, 'POST', {});
      setApps(current => current && current.filter(item => item.id !== app.id));
      setNote(t.unlinked(app.name));
      title.current?.focus();
    } catch (failure) { setError(failure instanceof Error && failure.message ? failure.message : common.somethingWrong); }
    setBusy(false);
  }
  const used = (at: string | null) => at ? t.used(format.ago(Date.parse(at))) : t.unused;
  return <section className="account-card" aria-labelledby="account-agents-title" aria-busy={busy}>
    <div className="account-card-head">
      <div><h3 id="account-agents-title" ref={title} tabIndex={-1}>{t.title}</h3><p>{t.text}</p></div>
      <button type="button" className="secondary" onClick={() => go(routes.connect)}>{t.connect}</button>
    </div>
    {keys && keys.length > 0 && <ul className="agent-keys" aria-label={t.keys}>{keys.map(key => <li key={key.id}>
      <div><b>{t.key(key.hint)}</b><span>{t.made(date(key.created_at))} · {used(key.last_used_at)}</span></div>
      <button type="button" className="secondary" disabled={busy} aria-label={t.revokeKey(key.hint)} onClick={() => void revoke(key)}>{t.revoke}</button>
    </li>)}</ul>}
    {apps && apps.length > 0 && <ul className="agent-keys is-apps" aria-label={t.apps}>{apps.map(app => <li key={app.id}>
      <div><b>{app.name}</b><span className="agent-app-host">{app.redirect_host.includes('://') ? t.appHostApp : t.appHost} <bdi>{app.redirect_host}</bdi></span><span>{t.linked(date(app.created_at))} · {used(app.last_used_at)}</span></div>
      <button type="button" className="secondary" disabled={busy} aria-label={t.unlinkApp(app.name, app.redirect_host)} onClick={() => void unlink(app)}>{t.unlink}</button>
    </li>)}</ul>}
    {error && <p role="alert" className="field-error">{error}</p>}
    <div role="status">{note && <p className="ob-note is-ok account-note">{note}</p>}</div>
  </section>;
}

// The delete button and its dialog (#17, E). Focus starts on Annuleren, so an
// Enter pressed by accident deletes nothing, and the delete button waits for
// the password.
function DeleteAccount({ api, email, deleted }: { api: API; email: string; deleted: (email: string) => void }) {
  const { account: t, common } = useT();
  const dialog = useRef<HTMLDialogElement>(null);
  const cancel = useRef<HTMLButtonElement>(null);
  const opener = useRef<HTMLButtonElement>(null);
  const field = useRef<HTMLInputElement>(null);
  const [password, setPassword] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  // An error puts focus back on the password, once it is enabled again.
  useEffect(() => { if (error && !busy) field.current?.focus(); }, [error, busy]);
  const show = () => { setPassword(''); setError(''); dialog.current?.showModal(); cancel.current?.focus(); };
  const hide = () => { if (busy) return; dialog.current?.close(); opener.current?.focus(); };
  async function remove() {
    if (!password || busy) return;
    setBusy(true); setError('');
    try {
      const answer = await api<{ email: string }>('/api/account/delete', 'POST', { password });
      dialog.current?.close();
      deleted(answer.email);
    } catch (failure) {
      // A browser may close the dialog on a second Escape, busy or not: the
      // error must be seen.
      if (dialog.current && !dialog.current.open) dialog.current.showModal();
      setError(failure instanceof Error && failure.message ? failure.message : common.somethingWrong);
      setBusy(false);
    }
  }
  return <>
    <button ref={opener} type="button" className="secondary account-danger" onClick={show}>{t.remove.button}</button>
    <dialog ref={dialog} id="delete-dialog" aria-labelledby="delete-title" aria-describedby="delete-stops delete-keeps" onCancel={event => { event.preventDefault(); hide(); }}>
      <h2 id="delete-title">{t.remove.dialogTitle}</h2>
      <p id="delete-stops">{t.remove.dialogStops}</p>
      <p id="delete-keeps">{t.remove.dialogKeeps}</p>
      <form noValidate onSubmit={event => { event.preventDefault(); void remove(); }}>
        {/* For password managers: whose password this is. */}
        <input type="email" hidden name="username" autoComplete="username" value={email} readOnly />
        <div className="field"><label htmlFor="delete-password">{t.remove.password}</label>
          <input ref={field} id="delete-password" type="password" autoComplete="current-password" value={password} disabled={busy} onChange={event => setPassword(event.target.value)} aria-invalid={error ? true : undefined} aria-describedby={error ? 'delete-error' : undefined} /></div>
        {error && <p id="delete-error" role="alert" className="field-error">{error}</p>}
        <div className="button-group">
          <button type="submit" className="primary account-danger" disabled={!password || busy}>{busy ? t.remove.deleting : t.remove.confirm}</button>
          <button ref={cancel} type="button" className="secondary" disabled={busy} onClick={hide}>{t.cancel}</button>
        </div>
      </form>
    </dialog>
  </>;
}
