import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react';
import { APIError } from './api';
import { useT, type Messages } from './i18n';
import { useFormat } from './i18n/format';
import type { AdminAccount, AdminAccountsView, API, PendingSignup, Session } from './types';

// Gebruikers (admins only, like Koppelingen): one hairline row per account in
// the Producten row style, a search field and a filter above, and the sign-ups
// that wait for their code below. A row's ⋯ menu signs the account out
// everywhere, sends a reset link, blocks or unblocks it, deletes it, or shows
// the server command that changes its role: roles never change here, so a
// stolen session can't make admins. Sign-out, block and delete ask first in a
// dialog that starts on Annuleren; reset and unblock act at once. Afterwards
// the row shows the account the server sends back, and a status line says
// what happened. What the server would refuse is off in the menu, with the
// reason in words under it.

type Filter = 'all' | 'active' | 'blocked' | 'deleted' | 'admins';
const filters: Filter[] = ['all', 'active', 'blocked', 'deleted', 'admins'];
const inFilter: Record<Filter, (account: AdminAccount) => boolean> = {
  all: () => true,
  active: account => account.blocked_ms === null && account.deleted_ms === null,
  blocked: account => account.blocked_ms !== null,
  deleted: account => account.deleted_ms !== null,
  admins: account => account.role === 'admin',
};
type Action = 'sign-out' | 'reset' | 'block' | 'unblock' | 'delete';
type Dialog = { kind: 'sign-out' | 'block' | 'delete' | 'role'; account: AdminAccount };
type Reason = keyof Messages['users']['why'];

// Why an action is off for an account, or null when it can be done. The
// server refuses the same, apart from signing out an account that is signed
// in nowhere, which would do nothing. With email off (mail false) no reset
// link can go out; that reason comes last, so a row says it only where it is
// what stops the reset.
function whyNot(account: AdminAccount, action: Action, mail: boolean): Reason | null {
  if (account.you) return 'you';
  if (action === 'unblock') return null;
  if (account.deleted_ms !== null) return 'deleted';
  if (action === 'sign-out') return account.sessions === 0 ? 'nowhere' : null;
  if (account.role === 'admin') return 'admin';
  if (action === 'reset' && account.blocked_ms !== null) return 'blocked';
  if (action === 'reset' && !mail) return 'mail';
  return null;
}
// A refusal that means this page shows an old state of the account: it was
// deleted, blocked, made an admin or removed meanwhile. The page loads again.
const stale = (failure: unknown) => failure instanceof APIError && (failure.status === 404 || ['admin.self', 'admin.target_admin', 'admin.target_deleted', 'admin.target_blocked'].includes(String(failure.body.code ?? '')));
// A wrong password, or too many: the delete dialog's password field's error.
const aboutPassword = (failure: unknown) => failure instanceof APIError && (failure.body.code === 'account.wrong_password' || failure.status === 429);
// The server's words; the browser's own ("Failed to fetch") stay out, as for the list.
const messageOf = (failure: unknown, fallback: string) => failure instanceof APIError && failure.message ? failure.message : fallback;
const menuId = (id: string) => `account-${id}-menu`;

// The server command that changes a role (docs/OPERATIONS.md). An address
// with anything a shell would read is quoted.
const quoted = (email: string) => /^[\w.+@-]+$/.test(email) ? email : `'${email.replace(/'/g, `'\\''`)}'`;
// i18n-ignore: a server command, the same in every language
export const roleCommand = (account: AdminAccount) => `docker compose run --rm migrate ${account.role === 'admin' ? 'remove-admin' : 'make-admin'} ${quoted(account.email)}`;

// session is the session as App last asked for it: App asks again when you
// come back to the tab, as make-admin or remove-admin may have run meanwhile.
// mail is false while the server sends no email: no reset links, and a delete
// sends no mail.
export function Users({ api, me, online, mail = true, session }: { api: API; me: string; online: boolean; mail?: boolean; session: Session | null }) {
  const { users: t, common } = useT();
  const [view, setView] = useState<AdminAccountsView | null>(null);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [query, setQuery] = useState('');
  const [filter, setFilter] = useState<Filter>('all');
  const [busy, setBusy] = useState(false);
  const [note, setNote] = useState('');
  const [error, setError] = useState('');
  const [dialog, setDialog] = useState<Dialog | null>(null);
  // The account whose ⋯ gets the focus back once the page has rendered.
  const [focus, setFocus] = useState<string | null>(null);
  const countLine = useRef<HTMLParagraphElement>(null);
  // A load that started before an action finished must not undo its row.
  const sequence = useRef(0);
  const load = useCallback(async () => {
    const asked = ++sequence.current;
    const answer = await api<AdminAccountsView>('/api/admin/accounts');
    if (asked === sequence.current) { setView(answer); setLoadError(null); }
  }, [api]);
  // Only a refusal the server words itself says more than "didn't load".
  const failed = useCallback((failure: unknown) => setLoadError(failure instanceof APIError ? failure.message : ''), []);
  // Another admin, or make-admin in a terminal, may have changed an account:
  // each new session from App loads the list again. Only after App has seen
  // it, so an account that lost its role never asks; App closes the page then.
  // A failure keeps the list on screen: the error shows only without one.
  useEffect(() => {
    let current = true;
    load().catch(failure => { if (current) failed(failure); });
    return () => { current = false; sequence.current++; };
  }, [load, failed, session]);
  useEffect(() => {
    if (!focus) return;
    // The row may have left the filter: the count line takes the focus then.
    (document.getElementById(menuId(focus)) ?? countLine.current)?.focus();
    setFocus(null);
  }, [focus]);
  function retry() {
    setLoadError(null);
    load().catch(failed);
  }
  const done: Record<Action, (account: AdminAccount) => string> = {
    'sign-out': ({ email }) => t.done.signOut(email), reset: ({ email }) => t.done.reset(email), block: ({ email }) => t.done.block(email), unblock: ({ email }) => t.done.unblock(email),
    // A blocked account can't log in, so it can't restore itself either.
    delete: ({ email, blocked_ms }) => t.done.remove(email, blocked_ms !== null, mail),
  };
  // Sends an action; the row then shows the account the server sends back.
  async function act(account: AdminAccount, action: Action, body: object = {}) {
    const answer = await api<{ account: AdminAccount }>(`/api/admin/accounts/${encodeURIComponent(account.id)}/${action}`, 'POST', body);
    sequence.current++;
    setView(current => current && { ...current, accounts: current.accounts.map(item => item.id === answer.account.id ? answer.account : item) });
    setNote(done[action](answer.account));
  }
  // A refusal on the page: the server's words, and a fresh look when the page was behind.
  function refused(failure: unknown) {
    setError(messageOf(failure, common.somethingWrong));
    if (stale(failure)) load().catch(() => {});
  }
  // Reset and unblock act at once.
  async function now(account: AdminAccount, action: 'reset' | 'unblock') {
    if (busy) return;
    setBusy(true); setNote(''); setError('');
    try { await act(account, action); }
    catch (failure) { refused(failure); }
    finally { setBusy(false); setFocus(account.id); }
  }
  function open(kind: Dialog['kind'], account: AdminAccount) { setNote(''); setError(''); setDialog({ kind, account }); }
  // The dialog has closed: focus goes back to the row's ⋯.
  function finish(failure?: unknown) {
    const account = dialog?.account;
    setDialog(null);
    if (failure !== undefined) refused(failure);
    if (account) setFocus(account.id);
  }

  const accounts = view?.accounts ?? [];
  const search = query.trim().toLowerCase();
  const found = search ? accounts.filter(account => account.email.toLowerCase().includes(search) || !!account.pending_email?.toLowerCase().includes(search)) : accounts;
  const shown = found.filter(inFilter[filter]);
  const signups = (view?.pending_signups ?? []).filter(signup => signup.email.toLowerCase().includes(search));
  return <section id="users" className="users" aria-label={t.list} aria-busy={!view && loadError === null}>
    {!view && loadError === null && <p role="status" className="field-note">{t.loading}</p>}
    {!view && loadError !== null && <div className="users-failed">
      <p role="alert">{t.failed}{loadError && <> {loadError}</>}</p>
      <button type="button" className="secondary" onClick={retry}>{t.retry}</button>
    </div>}
    {view && <>
      <div className="users-toolbar">
        <div className="field users-search"><label htmlFor="users-search">{t.search}</label>
          <input id="users-search" type="search" inputMode="email" autoCapitalize="none" spellCheck={false} autoComplete="off" value={query} onChange={event => setQuery(event.target.value)} /></div>
        <div className="field users-filter"><label htmlFor="users-filter">{t.show}</label>
          <select id="users-filter" value={filter} onChange={event => setFilter(event.target.value as Filter)}>
            {filters.map(name => <option key={name} value={name}>{t.filters[name](accounts.filter(inFilter[name]).length)}</option>)}
          </select></div>
      </div>
      <p ref={countLine} id="users-count" className="users-count" role="status" tabIndex={-1}>{t.count(shown.length, accounts.length)}</p>
      <div role="status">{note && <p className="users-note">{note}</p>}</div>
      {error && <p role="alert" className="users-error">{error}</p>}
      {shown.length > 0 && <div className="user-list">{shown.map(account => <AccountRow key={account.id} account={account} disabled={busy || !online} mail={mail} open={open} now={now} />)}</div>}
      {!shown.length && <p className="empty-note">{search ? t.none.search(query.trim()) : t.none[filter]}
        {(search || filter !== 'all') && <> <button type="button" className="link-button" onClick={() => { setQuery(''); setFilter('all'); }}>{t.showAll}</button></>}</p>}
      <Pending signups={signups} searching={!!search} />
    </>}
    {dialog && (dialog.kind === 'role' ? <RoleDialog account={dialog.account} finish={finish} />
      : <ConfirmDialog kind={dialog.kind} account={dialog.account} me={me} mail={mail} act={body => act(dialog.account, dialog.kind as Action, body)} finish={finish} />)}
  </section>;
}

// One account: the email, its status and role, since when and when it last
// logged in, a new address that waits; its products and sessions; the ⋯ menu.
function AccountRow({ account, disabled, mail, open, now }: {
  account: AdminAccount; disabled: boolean; mail: boolean;
  open: (kind: Dialog['kind'], account: AdminAccount) => void;
  now: (account: AdminAccount, action: 'reset' | 'unblock') => void;
}) {
  const { users: t } = useT(), format = useFormat();
  const menu = useRef<HTMLDetailsElement>(null);
  const day = (ms: number) => new Date(ms).toLocaleDateString(format.locale, { day: 'numeric', month: 'short', year: 'numeric' });
  const blocked = account.blocked_ms !== null, deleted = account.deleted_ms !== null;
  const state = deleted ? 'deleted' : blocked ? 'blocked' : 'active';
  const status = deleted ? <>{t.deletedOn(day(account.deleted_ms!))}{blocked && <> · {t.blockedToo}</>}</> : blocked ? t.blockedSince(day(account.blocked_ms!)) : t.active;
  const items: { key: string; label: string; reason: Reason | null; danger?: boolean; run: () => void }[] = [
    { key: 'sign-out', label: t.actions.signOut, reason: whyNot(account, 'sign-out', mail), run: () => open('sign-out', account) },
    { key: 'reset', label: t.actions.reset, reason: whyNot(account, 'reset', mail), run: () => now(account, 'reset') },
    blocked ? { key: 'unblock', label: t.actions.unblock, reason: whyNot(account, 'unblock', mail), run: () => now(account, 'unblock') }
      : { key: 'block', label: t.actions.block, reason: whyNot(account, 'block', mail), run: () => open('block', account) },
    { key: 'role', label: t.actions.role, reason: null, run: () => open('role', account) },
    { key: 'delete', label: t.actions.remove, reason: whyNot(account, 'delete', mail), danger: true, run: () => open('delete', account) },
  ];
  // Each reason once, under the items; the items it turns off point to it.
  const reasons = [...new Set(items.flatMap(item => item.reason ? [item.reason] : []))];
  const reasonId = (reason: Reason) => `account-${account.id}-why-${reason}`;
  // Closes the menu with the focus on its ⋯, not on an item that has gone.
  const close = () => { if (menu.current) { menu.current.open = false; menu.current.querySelector('summary')?.focus(); } };
  const pick = (run: () => void) => { close(); run(); };
  return <article className={'user-row is-' + state} aria-label={account.email}>
    <div className="user-main">
      <h3 className="user-email">{account.email}{account.you && <>{' '}<span className="user-you">{t.you}</span></>}</h3>
      <p className="user-state"><span className={'user-dot is-' + state} aria-hidden="true" />{status}<span aria-hidden="true"> · </span>{t.roles[account.role]}</p>
      <p className="user-meta">{t.since(day(account.created_ms))} · {account.last_sign_in_ms !== null ? t.lastSignIn(format.ago(account.last_sign_in_ms)) : t.neverSignedIn}</p>
      {account.pending_email && <p className="user-pending">{t.pendingEmail(account.pending_email)}</p>}
    </div>
    <div className="user-side">
      <span>{t.products(account.products, account.active_products)}</span>
      <span>{t.sessions(account.sessions)}</span>
    </div>
    <div className="user-controls">
      <details className="row-menu" ref={menu} onKeyDown={event => { if (event.key === 'Escape' && menu.current?.open) close(); }}>
        <summary id={menuId(account.id)} aria-label={t.menu(account.email)}><svg viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><circle cx="5" cy="12" r="1.8" /><circle cx="12" cy="12" r="1.8" /><circle cx="19" cy="12" r="1.8" /></svg></summary>
        <div className="row-menu-list user-menu">
          {items.map(item => <button key={item.key} type="button" className={item.danger ? 'danger-text' : undefined}
            disabled={!!item.reason || item.key !== 'role' && disabled} aria-describedby={item.reason ? reasonId(item.reason) : undefined} onClick={() => pick(item.run)}>{item.label}</button>)}
          {reasons.length > 0 && <div className="user-menu-why">{reasons.map(reason => <p key={reason} id={reasonId(reason)}>{t.why[reason]}</p>)}</div>}
        </div>
      </details>
    </div>
  </article>;
}

// Sign-ups that wait for their code or link (#18); nothing to do with them here.
function Pending({ signups, searching }: { signups: PendingSignup[]; searching: boolean }) {
  const { users: { pending: t } } = useT(), format = useFormat();
  return <section className="users-pending" aria-labelledby="users-pending-title">
    <h3 id="users-pending-title" className="list-heading">{t.title} <span>{signups.length}</span></h3>
    <p className="users-pending-note">{t.note}</p>
    {signups.length > 0 ? <ul className="pending-list">{signups.map(signup => <li key={signup.email + signup.started_ms}>
      <span className="pending-email">{signup.email}</span>
      <span className="pending-meta">{t.started(format.ago(signup.started_ms))} · {signup.expires_ms > Date.now() ? t.expires(format.time(signup.expires_ms)) : t.expired}</span>
    </li>)}</ul> : !searching && <p className="users-pending-none">{t.none}</p>}
  </section>;
}

// Overal uitloggen, Blokkeren and Account verwijderen ask first. Focus starts
// on Annuleren, so an Enter pressed by accident does nothing; deleting also
// asks for the admin's own password. A wrong password keeps the dialog open,
// with the error under the field.
function ConfirmDialog({ kind, account, me, mail, act, finish }: {
  kind: 'sign-out' | 'block' | 'delete'; account: AdminAccount; me: string; mail: boolean;
  act: (body: object) => Promise<void>;
  // Closes it; with a refusal that showed the page was behind, the page says so.
  finish: (failure?: unknown) => void;
}) {
  const { users: t, common } = useT();
  const dialog = useRef<HTMLDialogElement>(null);
  const cancel = useRef<HTMLButtonElement>(null);
  const field = useRef<HTMLInputElement>(null);
  const [password, setPassword] = useState('');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<{ text: string; field: boolean } | null>(null);
  useLayoutEffect(() => { dialog.current?.showModal(); cancel.current?.focus(); }, []);
  // An error about the password puts focus back on it, once it is enabled again.
  useEffect(() => { if (error?.field && !busy) field.current?.focus(); }, [error, busy]);
  const hide = () => { if (busy) return; dialog.current?.close(); finish(); };
  async function confirm() {
    if (busy || kind === 'delete' && !password) return;
    setBusy(true); setError(null);
    try {
      await act(kind === 'delete' ? { password } : {});
      dialog.current?.close(); finish();
    } catch (failure) {
      setBusy(false);
      if (stale(failure)) { dialog.current?.close(); finish(failure); return; }
      // A browser may close the dialog on a second Escape, busy or not: the error must be seen.
      if (dialog.current && !dialog.current.open) dialog.current.showModal();
      setError({ text: messageOf(failure, common.somethingWrong), field: kind === 'delete' && aboutPassword(failure) });
    }
  }
  const text = kind === 'sign-out' ? t.signOutDialog : kind === 'block' ? t.blockDialog : t.removeDialog;
  return <dialog ref={dialog} id="user-dialog" className="user-dialog" aria-labelledby="user-dialog-title" aria-describedby="user-dialog-text" onCancel={event => { event.preventDefault(); hide(); }}>
    <h2 id="user-dialog-title">{text.title}</h2>
    {kind === 'delete' ? <div id="user-dialog-text"><p>{t.removeDialog.stops(account.email, mail)}</p><p>{account.blocked_ms !== null ? t.removeDialog.keepsBlocked : t.removeDialog.keeps}</p></div>
      : kind === 'block' ? <div id="user-dialog-text"><p>{t.blockDialog.text(account.email)}</p><p>{t.blockDialog.holds}</p></div>
      : <p id="user-dialog-text">{t.signOutDialog.text(account.email, account.sessions)}</p>}
    <form noValidate onSubmit={event => { event.preventDefault(); void confirm(); }}>
      {kind === 'delete' && <>
        {/* For password managers: whose password this is, the admin's own. */}
        <input type="email" hidden name="username" autoComplete="username" value={me} readOnly />
        <div className="field"><label htmlFor="user-dialog-password">{t.removeDialog.password}</label>
          <input ref={field} id="user-dialog-password" type="password" autoComplete="current-password" value={password} disabled={busy} onChange={event => setPassword(event.target.value)}
            aria-invalid={error?.field || undefined} aria-describedby={(error?.field ? 'user-dialog-error ' : '') + 'user-dialog-password-note'} />
          <span id="user-dialog-password-note" className="field-note">{t.removeDialog.passwordNote}</span>
        </div>
      </>}
      {error && <p id="user-dialog-error" role="alert" className="field-error">{error.text}</p>}
      <div className="button-group">
        <button type="submit" className={'primary' + (kind === 'delete' ? ' account-danger' : '')} disabled={busy || kind === 'delete' && !password}>{busy ? text.busy : text.confirm}</button>
        <button ref={cancel} type="button" className="secondary" disabled={busy} onClick={hide}>{t.cancel}</button>
      </div>
    </form>
  </dialog>;
}

// Rol wijzigen: the exact make-admin or remove-admin for this address, to run
// on the server, with a copy button. The page itself never changes a role.
function RoleDialog({ account, finish }: { account: AdminAccount; finish: () => void }) {
  const { users: { roleDialog: t } } = useT();
  const dialog = useRef<HTMLDialogElement>(null);
  const copyButton = useRef<HTMLButtonElement>(null);
  const [copied, setCopied] = useState(false);
  const timer = useRef(0);
  useLayoutEffect(() => { dialog.current?.showModal(); copyButton.current?.focus(); return () => window.clearTimeout(timer.current); }, []);
  const command = roleCommand(account);
  const admin = account.role === 'admin';
  async function copy() {
    try { await window.navigator.clipboard.writeText(command); }
    catch { return; }
    setCopied(true);
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setCopied(false), 2000);
  }
  const hide = () => { dialog.current?.close(); finish(); };
  return <dialog ref={dialog} id="role-dialog" className="user-dialog" aria-labelledby="role-dialog-title" aria-describedby="role-dialog-text role-dialog-why" onCancel={event => { event.preventDefault(); hide(); }}>
    <h2 id="role-dialog-title">{t.title}</h2>
    <p id="role-dialog-text">{t.now[account.role](account.email)} {admin ? t.toUser : t.toAdmin}</p>
    <div className="command-box"><code>{command}</code>
      <button ref={copyButton} type="button" className="secondary" onClick={() => void copy()}>{copied ? t.copied : t.copy}</button></div>
    <span className="visually-hidden" role="status">{copied ? t.copiedStatus : ''}</span>
    <p id="role-dialog-why">{t.why}</p>
    {(admin || account.deleted_ms !== null) && <p className="user-dialog-note">{admin ? t.lastAdmin : t.deleted}</p>}
    <div className="button-group"><button type="button" className="secondary" onClick={hide}>{t.close}</button></div>
  </dialog>;
}
