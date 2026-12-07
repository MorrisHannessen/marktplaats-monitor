import { Fragment, useCallback, useEffect, useLayoutEffect, useRef, useState, type MouseEvent } from 'react';
import { APIError, createAPI, unauthorizedEvent } from './api';
import { Landing, TrackBox } from './Landing';
import { AuthPage, CodeSignInPage, ConnectPage, ForgotPasswordPage, NewPasswordPage, passwordChanged, StartPage } from './Onboarding';
import { ConsentPage, forgetAuthorize, rememberAuthorize, takeAuthorize } from './Consent';
import { blockLeaving, go, knownPath, replaceAddress, routes, sitePages, useLocation } from './router';
import { NotFoundPage, SitePageFor } from './Pages';
import { rememberSignedIn, wasSignedIn } from './Site';
import { AccountPage } from './Account';
import { accountDeleted, ConfirmAccountPage, ConfirmEmailPage, DeletedPage, UndoEmailPage } from './AccountLinks';
import { AppMenu } from './AppMenu';
import { LangContext, messages, useT, type Lang } from './i18n';
import { useFormat } from './i18n/format';
import { rememberLang } from './LanguageSwitch';
import { searchIdeasFor } from './landingDemo';
import { BrandTitle } from './Lookout';
import { atLimit, Products, replaceable } from './Dashboard';
import { freshCount, Overview, useSnapshots } from './Overview';
import { AddProduct } from './AddProduct';
import { FirstProduct } from './FirstProduct';
import { ProductPage } from './Product';
import { PriceChecker } from './PriceChecker';
import { NegotiationsPage, PickupsCard, WaitingCard, usePickups, useWaiting } from './Negotiations';
import { Editor } from './Editor';
import { Messaging } from './Messaging';
import { AI } from './AI';
import { ConnectionRows, type Connection, type ConnectionBadge } from './Connections';
import { Telegram, type TelegramDraft } from './Telegram';
import { TelegramCard } from './TelegramCard';
import { Users } from './Users';
import { Scrapers } from './Scrapers';
import { DealRules } from './DealRules';
import { MarktplaatsSession, sessionBadge, useMarktplaatsSession } from './MarktplaatsSession';
import type { Tab } from './fields';
import { watchPath, type API, type Config, type DashboardView, type Session, type SettingsView, type TelegramLink, type Watch } from './types';

const defaultAPI = createAPI();
const visitKey = 'last-visit-ms';
let visitCache: number | null | undefined;
// When the app was last opened, read once per page load so every render agrees on what is new.
function previousVisit() {
  if (visitCache === undefined) {
    try { const stored = Number(window.localStorage.getItem(visitKey)); visitCache = stored > 0 ? stored : null; window.localStorage.setItem(visitKey, String(Date.now())); }
    catch { visitCache = null; }
  }
  return visitCache;
}
// product is one product's own page with its deals: no tab of its own, it opens from Producten.
// connections is one shared connection's page; it opens from Profiel's Koppelingen group.
type Page = 'dashboard' | 'products' | 'product' | 'price-checker' | 'negotiations' | 'connections' | 'users' | 'scrapers' | 'deal-rules';
// Only admins get these: the shared connections, the accounts, the scrapers and the deal rules.
const adminPages: readonly Page[] = ['connections', 'users', 'scrapers', 'deal-rules'];
// The AI buyer's negotiations (#80): only admins until #83, but not an admin tool, so not in that group.
const buyerPages: readonly Page[] = ['negotiations'];
const hiddenFor = (admin: boolean, id: Page) => !admin && (adminPages.includes(id) || buyerPages.includes(id));
// A phone's bottom bar holds only these three; the other pages are in the menu (style.css hides them per width).
const barPages: readonly Page[] = ['dashboard', 'products'];
const sidebarKey = 'sidebar-collapsed';
// The pages of signing in or up, where an app's question (/oauth/authorize) is kept.
const authFlow = new Set<string>([routes.login, routes.start, routes.signup, routes.confirmAccount, routes.forgot, routes.newPassword]);
const destinations = [
  { id: 'dashboard', icon: 'M3 3h7v11H3z M14 3h7v6h-7z M3 18h7v3H3z M14 13h7v8h-7z' },
  { id: 'products', icon: 'M3 3h7v7H3z M14 3h7v7h-7z M3 14h7v7H3z M14 14h7v7h-7z' },
  { id: 'price-checker', icon: 'M3 21h18 M6 17v-5 M12 17V7 M18 17V3' },
  { id: 'negotiations', icon: 'M4 5h16v11H10l-5 4v-4H4z M8 9h8 M8 12h5' },
  { id: 'users', icon: 'M9 11a3.5 3.5 0 1 0 0-7 3.5 3.5 0 0 0 0 7Z M2.5 20c1.1-3.1 3.6-4.7 6.5-4.7s5.4 1.6 6.5 4.7 M15.5 4.3a3.5 3.5 0 0 1 0 6.4 M18 15.6c1.6.6 2.8 2 3.5 4.4' },
  { id: 'scrapers', icon: 'M3 4h18v6H3z M3 14h18v6H3z M7 7h.01 M7 17h.01' },
  { id: 'deal-rules', icon: 'M4 6h10 M18 6h2 M4 12h4 M12 12h8 M4 18h12 M20 18h0 M16 4v4 M10 10v4 M18 16v4' },
] as const;
// The page's language comes from its address; every screen below reads it with useT().
// The dashboard's message after a restore (#17).
function restoredText(restored: NonNullable<Session['restored']>, lang: Lang) {
  const t = messages[lang].account;
  if (restored.kept_archived > 0) return t.restoredKept(restored.kept_archived);
  return restored.products > 0 ? t.restored : t.restoredNone;
}

export function App(props: { api?: API; pollInterval?: number; visit?: number | null }) {
  const { lang } = useLocation();
  useEffect(() => { document.documentElement.lang = lang; }, [lang]);
  return <LangContext.Provider value={lang}><Screens {...props} /></LangContext.Provider>;
}

function Screens({ api = defaultAPI, pollInterval = 4000, visit = previousVisit() }: { api?: API; pollInterval?: number; visit?: number | null }) {
  const [page, setPage] = useState<Page>(() => new URLSearchParams(window.location.search).has('account') ? 'connections' : 'dashboard');
  const { app: t, common, dashboard: dashboardText, overview: overviewText, account: accountText, session: sessionText, negotiations: negotiationsText } = useT(), format = useFormat();
  // Back from connecting a Marktplaats account (?account=), its page opens.
  const [connection, setConnection] = useState<Connection>(() => new URLSearchParams(window.location.search).has('account') ? 'marktplaats' : 'telegram');
  const [overviewWatchID, setOverviewWatchID] = useState('');
  const [productID, setProductID] = useState('');
  // Which deals the product page opens on: the saved ones, or all (from the dashboard's Te koop nu).
  const [productView, setProductView] = useState<'saved' | 'all'>('saved');
  // The sidebar folded to a rail of icons, as this browser last left it.
  const [collapsed, setCollapsed] = useState(() => { try { return window.localStorage.getItem(sidebarKey) === '1'; } catch { return false; } });
  const collapse = (next: boolean) => { setCollapsed(next); try { window.localStorage.setItem(sidebarKey, next ? '1' : '0'); } catch { /* it stays for this page load */ } };
  const [session, setSessionState] = useState<Session | null>(null);
  // Whether the server sends email comes with /api/session. The sessions that
  // other routes answer with (log-in, sign-up, the language) may leave it out,
  // so a session without it keeps the last one known.
  const setSession = useCallback((next: Session | null | ((current: Session | null) => Session | null)) => setSessionState(current => {
    const value = typeof next === 'function' ? next(current) : next;
    return value && value.mail === undefined && current?.mail !== undefined ? { ...value, mail: current.mail } : value;
  }), []);
  // Email is on unless the server says it is off; an older server doesn't say.
  const mail = session?.mail !== false;
  const signedIn = session?.authenticated === true;
  // Remembered so the next page load can keep room for the right buttons
  // while it asks (Site.tsx). Not when the server couldn't be reached.
  useEffect(() => { if (session?.authenticated || session?.required) rememberSignedIn(session.authenticated); }, [session]);
  const location = useLocation();
  // Signed in, the sign-up, log-in and password pages have nothing left to do.
  // The password pages work either way: a reset ends every session anyway.
  const signInPage = location.path === routes.start || location.path === routes.signup || location.path === routes.login;
  const onAccount = location.path === routes.account;
  // On an app's sign-in (/oauth/authorize): the password sign-in instead of the code.
  const [withPassword, setWithPassword] = useState(false);
  useEffect(() => { if (signedIn && signInPage) go(routes.home, true); }, [signedIn, signInPage]);
  // Signed in or up after an app asked for the account: back to its question,
  // also when sign-up went through Gratis starten and the email's code.
  useEffect(() => {
    if (session === null || location.path === routes.authorize) return;
    // Signed out somewhere else than signing in or up: the question is dropped.
    if (!signedIn) { if (!authFlow.has(location.path)) forgetAuthorize(); return; }
    const back = takeAuthorize();
    if (back) go(routes.authorize + back, true);
  }, [session, signedIn, location.path]);
  // Only admins manage the shared connections.
  const admin = session?.account?.role === 'admin';
  // The AI buyer's Marktplaats session (#74): its badge and its section on the Marktplaats page.
  const [mpSession, setMpSession, mpSessionFailed, retryMpSession] = useMarktplaatsSession(api, admin);
  const [expired, setExpired] = useState(false);
  const pendingPrompt = useRef('');
  // While a product typed on the homepage is being followed, the first-visit questions wait.
  const [trackingPrompt, setTrackingPrompt] = useState(false);
  const [dashboard, setDashboard] = useState<DashboardView | null>(null);
  const [editor, setEditor] = useState<SettingsView | null>(null);
  // The prompt a new product starts from; null when not adding one.
  const [adding, setAdding] = useState<string | null>(null);
  const [editorTab, setEditorTab] = useState<Tab>('search');
  const [dirty, setDirty] = useState(false);
  // The Koopregels tab's own unsaved flag (#76): only leaving looks at both.
  const [buyDirty, setBuyDirty] = useState(false);
  const unsaved = dirty || buyDirty;
  const [accountReturn] = useState(() => new URLSearchParams(window.location.search).get('account'));
  const [online, setOnline] = useState(false);
  // The open questions of the AI buyer (#80): the Dashboard card and the menu's count.
  const waiting = useWaiting(api, admin && signedIn && online);
  const pickups = usePickups(api, admin && signedIn && online);
  const [negotiationID, setNegotiationID] = useState<string | null>(null);
  const [attempted, setAttempted] = useState(false);
  const [working, setWorking] = useState(false);
  const [message, setMessage] = useState(() => accountReturn === 'connected' ? { text: t.accountConnected, success: true } : accountReturn === 'cancelled' ? { text: t.accountCancelled, success: false } : { text: '', success: false });
  const [archive, setArchive] = useState<{ id: string; revision: number; query: string } | null>(null);
  // The last swap (#15), for its banner and Ongedaan maken: the product that
  // stopped, archived at revision, and the one that replaced it.
  const [swap, setSwap] = useState<{ from: { id: string; revision: number; query: string; active: boolean }; to: { id: string; query: string; max: number | null } } | null>(null);
  const [telegramDraft, setTelegramDraft] = useState<TelegramDraft>({ token: '', dirty: false });
  // The product just added: the dashboard asks once to connect Telegram for it,
  // with or without a max. Without one, the popup says a max comes first.
  const [askTelegram, setAskTelegram] = useState<Config | null>(null);
  const [leaving, setLeaving] = useState(false);
  const busy = useRef(false);
  const refreshSequence = useRef(0);
  const pendingReads = useRef(0);
  const leaveDialog = useRef<HTMLDialogElement>(null);
  const heading = useRef<HTMLHeadingElement>(null);
  const main = useRef<HTMLElement>(null);
  const navigationTrigger = useRef<HTMLElement | null>(null);
  // Where to go once the user agrees to drop their changes: a page, or Product toevoegen.
  const pendingPage = useRef<Page | 'add'>('products');
  // A page outside the app (the account menu's site pages) to open once the user agrees to leave.
  const pendingPath = useRef<string | null>(null);
  // For Back and Forward: going there after all, as the browser would have.
  const pendingLeave = useRef<(() => void) | null>(null);
  // The connection left for Profiel: its row takes the focus there, not the heading at the top.
  const cameFrom = useRef<Connection | null>(null);
  // The connection a Profiel row asked for, while the leave dialog asks first.
  const pendingConnection = useRef<Connection>('telegram');
  const notify = (text: string, success = false) => setMessage({ text, success });
  const snapshots = useSnapshots(api, dashboard?.watches ?? [], online && signedIn);
  const fresh = dashboard?.watches.reduce((total, watch) => total + freshCount(snapshots.of(watch)?.data, visit), 0) ?? 0;
  const refresh = useCallback(async () => {
    const sequence = ++refreshSequence.current;
    pendingReads.current++;
    try {
      const data = await api<DashboardView>('/api/watches');
      if (sequence === refreshSequence.current) { setDashboard(data); setOnline(true); }
    } catch {
      if (sequence === refreshSequence.current) setOnline(false);
    } finally { pendingReads.current--; if (sequence === refreshSequence.current) setAttempted(true); }
  }, [api]);
  useEffect(() => {
    let active = true;
    api<Session>('/api/session').then(result => { if (active) setSession(result); }).catch(() => { if (active) { setSession({ required: false, authenticated: false }); setOnline(false); setAttempted(true); } });
    // Any 401 from the server sends the app back to sign-in; unsaved edits are kept in memory.
    // A request sent before this browser got a new session (a password change,
    // "sign out everywhere") gets a 401 too, so ask first whether this browser
    // is still signed in.
    const expire = () => {
      const end = () => { if (active) { setExpired(true); setSession(current => current?.authenticated === false ? current : { required: true, authenticated: false }); } };
      api<Session>('/api/session').then(result => { if (!result.authenticated) end(); }).catch(end);
    };
    window.addEventListener(unauthorizedEvent, expire);
    return () => { active = false; window.removeEventListener(unauthorizedEvent, expire); };
  }, [api]);
  // A role changes on the server (make-admin), so look again when the user comes back to this tab.
  useEffect(() => {
    if (!signedIn) return;
    let active = true;
    const recheck = () => { api<Session>('/api/session').then(result => { if (active && result.authenticated) setSession(result); }).catch(() => {}); };
    window.addEventListener('focus', recheck);
    return () => { active = false; window.removeEventListener('focus', recheck); };
  }, [api, signedIn]);
  useEffect(() => { if (signedIn && hiddenFor(admin, page)) setPage('dashboard'); }, [signedIn, admin, page]);
  useEffect(() => {
    if (!signedIn) return;
    void refresh();
    const interval = setInterval(() => { if (!busy.current && !pendingReads.current) void refresh(); }, pollInterval);
    return () => { clearInterval(interval); refreshSequence.current++; };
  }, [refresh, pollInterval, signedIn]);
  useEffect(() => {
    // A product typed on the homepage before signing up is tracked straight away.
    if (!signedIn || !pendingPrompt.current) return;
    const prompt = pendingPrompt.current; pendingPrompt.current = '';
    setTrackingPrompt(true);
    void track(prompt).finally(() => setTrackingPrompt(false));
  }, [signedIn]);
  useEffect(() => {
    if (!unsaved && !telegramDraft.dirty) return;
    const warn = (event: BeforeUnloadEvent) => { event.preventDefault(); event.returnValue = ''; };
    window.addEventListener('beforeunload', warn);
    return () => window.removeEventListener('beforeunload', warn);
  }, [unsaved, telegramDraft.dirty]);
  useEffect(() => {
    // Keep the OAuth outcome out of the URL so a reload returns to the normal start page.
    if (accountReturn !== null) replaceAddress(window.location.pathname);
  }, [accountReturn]);
  // Back or Forward with unsaved changes stays and asks first, as a link does (#127).
  useEffect(() => {
    if (!unsaved) return;
    // A Telegram token typed but not linked isn't asked about, as with a link.
    // With the dialog open already, it keeps asking about where it was going.
    return blockLeaving((to, _lang, leave) => {
      if (leaveDialog.current?.open) return true;
      pendingPath.current = to; pendingLeave.current = leave;
      navigationTrigger.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
      setLeaving(true);
      return true;
    });
  }, [unsaved]);
  useEffect(() => {
    if (leaving) leaveDialog.current?.showModal();
    else if (leaveDialog.current?.open) leaveDialog.current.close();
  }, [leaving]);
  async function task(action: () => Promise<void>) {
    if (busy.current) return;
    busy.current = true; refreshSequence.current++; setWorking(true);
    try { await action(); }
    catch (error) { notify(error instanceof Error ? error.message : common.somethingWrong); }
    finally { busy.current = false; setWorking(false); }
  }
  // Linking, unlinking and blocking turn alerts on or off, which moves the open
  // product's revision. A clean form follows; unsaved edits get the usual conflict.
  const telegramReady = dashboard?.telegram.ready;
  // No products yet: the dashboard asks three questions instead (FirstProduct.tsx).
  const firstVisit = page === 'dashboard' && !editor && adding === null && !onAccount && !trackingPrompt && dashboard?.watches.length === 0;
  const seenReady = useRef(telegramReady);
  useEffect(() => {
    const before = seenReady.current;
    seenReady.current = telegramReady;
    if (before === undefined || telegramReady === undefined || before === telegramReady || !editor || dirty) return;
    void task(async () => setEditor(await api<SettingsView>(watchPath(editor.id))));
  }, [telegramReady]);
  useLayoutEffect(() => {
    const row = onAccount && cameFrom.current ? main.current?.querySelector<HTMLButtonElement>(`[data-connection="${cameFrom.current}"]`) : null;
    cameFrom.current = null;
    if (row) { row.scrollIntoView?.({ block: 'center' }); row.focus({ preventScroll: true }); return; }
    // Arrive at the page heading, keeping the return action in view.
    main.current?.scrollIntoView?.({ block: 'start' });
    heading.current?.focus({ preventScroll: true });
  }, [editor?.id, adding !== null, page, signedIn, location.path, firstVisit]);
  const tracking = (config: Config) => t.tracking(config.search.query, config.notifications.max_price_eur ? format.euro(config.notifications.max_price_eur * 100) : undefined);
  function track(prompt: string) {
    return task(async () => {
      let view: SettingsView;
      try { view = await api<SettingsView>('/api/track', 'POST', { prompt }); }
      catch (failure) {
        // A normal account that follows a product already (#15): Product
        // toevoegen opens with the prompt and offers the swap. Nothing is
        // replaced without a click.
        if (!(failure instanceof APIError && failure.body.code === 'watch.account_limit')) throw failure;
        await refresh();
        setEditor(null); setAdding(prompt); setDirty(false); setPage('dashboard'); notify('');
        return;
      }
      await refresh();
      setEditor(null); setAdding(null); setDirty(false); setOverviewWatchID(view.id); setPage('dashboard');
      setArchive(null); setSwap(null); setAskTelegram(view.config);
      notify(tracking(view.config), true);
    });
  }
  // New products are created paused on the server, then started straight away.
  // With replace, the server stops that product in the same step: a swap.
  function create(config: Config, replace?: { id: string; revision: number }) {
    void task(async () => {
      const from = replace ? dashboard?.watches.find(w => w.id === replace.id) : undefined;
      const view = await api<SettingsView>('/api/watches', 'POST', replace ? { config, replace } : { config });
      let started = true;
      try { await api(watchPath(view.id) + '/monitor', 'POST', { action: 'start', revision: view.revision }); }
      catch { started = false; }
      await refresh();
      setAdding(null); setDirty(false); setOverviewWatchID(view.id); setPage('dashboard'); setAskTelegram(config);
      // An undo for an earlier archive or swap would now be past the limit.
      setArchive(null);
      setSwap(from ? { from: { id: from.id, revision: from.revision + 1, query: from.config.search.query, active: from.config.monitor.enabled }, to: { id: view.id, query: config.search.query, max: config.notifications.max_price_eur } } : null);
      if (from && started) notify('');
      else notify(started ? tracking(config) : t.addedNotStarted(config.search.query), started);
    });
  }
  // Ongedaan maken after a swap: the product that stopped comes back, started
  // again if it was, and the one that replaced it stops.
  function undoSwap() {
    void task(async () => {
      if (!swap) return;
      const to = dashboard?.watches.find(w => w.id === swap.to.id);
      if (!to) throw new Error(t.productGone);
      const back = await api<SettingsView>(watchPath(swap.from.id) + '/restore', 'POST', { revision: swap.from.revision, replace: { id: to.id, revision: to.revision } });
      if (swap.from.active) await api(watchPath(back.id) + '/monitor', 'POST', { action: 'start', revision: back.revision });
      setSwap(null); setOverviewWatchID(back.id); await refresh();
      notify(t.swappedBack(swap.from.query), true);
    });
  }
  // Signed in, the switch saves the language on the account: alerts and emails use it too.
  async function switchLanguage(lang: Lang) {
    try { setSession(await api<Session>('/api/account/language', 'PUT', { language: lang })); }
    catch { /* the page still switches; the account keeps its old language */ }
  }
  // What signing out forgets, so the next account doesn't see this one's products.
  function forgetSignedIn() {
    setEditor(null); setAdding(null); setDirty(false); setDashboard(null); setAttempted(false); setPage('dashboard'); setAskTelegram(null); notify('');
  }
  // The server ended this browser's session: a reset, a delete, an undone
  // email change.
  function signedOutHere() {
    forgetSignedIn();
    setExpired(false);
    setSession(current => ({ required: current?.required ?? true, authenticated: false, account: null }));
  }
  function signOut() {
    void task(async () => {
      const result = await api<Session>('/api/logout', 'POST', {});
      forgetSignedIn();
      setSession(result);
      if (onAccount) go(routes.home, true);
    });
  }
  // Products to type in the add field: the homepage list, minus what is already tracked.
  const tracked = new Set(dashboard?.watches.map(watch => watch.config.search.query.trim().toLowerCase()));
  const nextIdeas = searchIdeasFor(location.lang).filter(idea => !tracked.has(idea.toLowerCase()));
  const watch = dashboard?.watches.find(w => w.id === editor?.id);
  const runtime = watch?.status ?? null;
  const missing = !!editor && !!dashboard && !watch;
  const stale = !!editor && !!watch && watch.revision !== editor.revision;
  const product = page === 'product' ? dashboard?.watches.find(w => w.id === productID) : undefined;
  function showPage(destination: Page) {
    if (onAccount) go(routes.home);
    setPage(destination); setEditor(null); setAdding(null); setDirty(false); setBuyDirty(false); setLeaving(false); notify('');
  }
  function navigate(destination: Page, trigger: HTMLButtonElement) {
    if (!onAccount && !editor && adding === null && page === destination) return;
    if (unsaved) { pendingPage.current = destination; pendingPath.current = null; pendingLeave.current = null; navigationTrigger.current = trigger; setLeaving(true); }
    else showPage(destination);
  }
  // Product toevoegen sits in the sidebar, so it can be pressed from any page.
  // Back from it returns to Producten or, from anywhere else, the dashboard.
  function showAdd() {
    if (onAccount) go(routes.home);
    if (page !== 'products') setPage('dashboard');
    setEditor(null); setAdding(''); setDirty(false); setBuyDirty(false); setLeaving(false); notify('');
  }
  function startAdding(trigger: HTMLButtonElement) {
    if (!onAccount && adding !== null) return;
    if (unsaved) { pendingPage.current = 'add'; pendingPath.current = null; pendingLeave.current = null; navigationTrigger.current = trigger; setLeaving(true); }
    else showAdd();
  }
  // The site's pages leave the app; unsaved changes would be lost, so ask first.
  function leaveTo(to: string, trigger: HTMLElement) {
    if (unsaved && to !== location.path) { pendingPath.current = to; pendingLeave.current = null; navigationTrigger.current = trigger; setLeaving(true); }
    else go(to);
  }
  // A row in Profiel's Koppelingen group opens that connection's own page.
  function openConnection(id: Connection, trigger: HTMLButtonElement) {
    pendingConnection.current = id;
    if (!unsaved) setConnection(id);
    navigate('connections', trigger);
  }
  // Keep editing: the dialog closes first, because while a modal is open the
  // rest of the page is inert and can't take the focus back.
  function keepEditing() {
    leaveDialog.current?.close();
    pendingPath.current = null; pendingLeave.current = null;
    setLeaving(false);
    navigationTrigger.current?.focus();
  }
  // Discarding closes it first too, so the next page's heading can take the focus.
  function discard() {
    leaveDialog.current?.close();
    const to = pendingPath.current, leave = pendingLeave.current;
    pendingPath.current = null; pendingLeave.current = null;
    if (to === null) {
      if (pendingPage.current === 'connections') setConnection(pendingConnection.current);
      if (pendingPage.current === 'add') showAdd(); else showPage(pendingPage.current);
      return;
    }
    setEditor(null); setAdding(null); setDirty(false); setBuyDirty(false); setLeaving(false); notify('');
    if (leave) leave(); else go(to);
  }
  // Account in the account menu opens the account page; a plain click asks first when there are unsaved changes.
  // The dialog gives the focus back to trigger: the link, or the app menu's button.
  function openAccount(event: MouseEvent<HTMLAnchorElement>, trigger: HTMLElement = event.currentTarget) {
    if (event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    leaveTo(routes.account, trigger);
  }
  async function watchAction(id: string, action: string) {
    await task(async () => {
      const current = dashboard?.watches.find(w => w.id === id);
      if (!current) throw new Error(t.productGone);
      const query = current.config.search.query;
      if (action === 'product' || action === 'product-all') { setProductID(id); setProductView(action === 'product-all' ? 'all' : 'saved'); showPage('product'); return; }
      if (action === 'edit') { setEditorTab('search'); setEditor(await api<SettingsView>(watchPath(id))); if (page !== 'product') setPage('products'); setDirty(false); notify(''); return; }
      if (action === 'archive') {
        const result = await api<{ revision: number }>(watchPath(id) + '/archive', 'POST', { revision: current.revision });
        setArchive({ id, revision: result.revision, query }); notify('');
      } else if (action === 'check') {
        await api(watchPath(id) + '/check', 'POST', {});
        notify(t.checkQueued(query), true);
      } else {
        await api(watchPath(id) + '/monitor', 'POST', { action: current.config.monitor.enabled ? 'pause' : 'start', revision: current.revision });
        notify(current.config.monitor.enabled ? t.paused(query) : t.started(query), true);
      }
      await refresh();
    });
    // A card moves to a different group after Start/Pause, with its ⋯ menu
    // closed: open it again and put the focus back on the switch.
    if (action === 'toggle') requestAnimationFrame(() => {
      const button = Array.from(main.current?.querySelectorAll<HTMLButtonElement>('[data-watch-action="toggle"]') ?? []).find(button => button.dataset.watchId === id);
      const menu = button?.closest('details');
      if (menu) menu.open = true;
      button?.focus({ preventScroll: true });
    });
    if (action === 'archive') requestAnimationFrame(() => main.current?.querySelector<HTMLButtonElement>('#undo-archive')?.focus({ preventScroll: true }));
  }
  // The max dragged on the dashboard's ruler: only the max changes, against the
  // revision the dashboard shows, so a change made elsewhere meanwhile is refused.
  function saveMax(watch: Watch, euros: number) {
    void task(async () => {
      // A first max with Telegram linked turns its alerts on, as linking does for
      // a product that has one. A max that was there keeps the alerts as they are.
      const first = watch.config.notifications.max_price_eur === null && !watch.config.notifications.enabled;
      const alerts = first && await api<TelegramLink>('/api/account/telegram').then(link => link.state === 'linked', () => false);
      const notifications = { ...watch.config.notifications, max_price_eur: euros, ...(alerts ? { enabled: true } : {}) };
      const config: Config = { ...watch.config, notifications };
      await api<SettingsView>(watchPath(watch.id), 'PUT', { config, revision: watch.revision });
      notify(overviewText.market.saved(watch.config.search.query, format.euro(euros * 100)), true);
      await refresh();
    });
  }
  function save(config: Config) {
    if (!editor) return;
    void task(async () => {
      const view = await api<SettingsView>(watchPath(editor.id), 'PUT', { config, revision: editor.revision });
      setDirty(false); setEditor(view); notify(t.settingsSaved, true);
      await refresh();
    });
  }
  const closeAsk = useCallback(() => setAskTelegram(null), []);
  // An admin page or part the server refused with web.admin_only: the session
  // says the role now, and the admin parts go.
  const roleLost = useCallback(() => { api<Session>('/api/session').then(result => { if (result.authenticated) setSession(result); }).catch(() => {}); }, [api]);
  // The question belongs to the moment after adding: it goes when the dashboard does.
  const onDashboard = page === 'dashboard' && !editor && adding === null;
  useEffect(() => { if (!onDashboard) setAskTelegram(null); }, [onDashboard]);
  // The dashboard's nudge names a product with a max price if there is one: that's what linking turns alerts on for.
  const shared = dashboard?.telegram;
  const connectionBadges: Record<Connection, ConnectionBadge> = {
    // Until the first answer, no badge: "Nog geen bot" would be a guess.
    telegram: !shared ? { text: '' } : shared.token_state === 'unreadable' ? { text: t.telegram.unreadable, tone: 'blocked' } : !shared.token_configured ? { text: t.telegram.notConnected }
      : shared.bot ? { text: t.telegram.ready, tone: 'running' } : { text: t.telegram.botUnknown },
    ai: { text: t.ai.badge }, marktplaats: sessionBadge(mpSession, sessionText) ?? { text: t.marktplaats.badge },
  };
  const nudged = dashboard?.watches.find(item => item.config.notifications.max_price_eur !== null) ?? dashboard?.watches[0];
  // The pages behind the footer links, and the 404 page, look the same signed in or not.
  const onSwitch = signedIn ? switchLanguage : undefined;
  const loading = <div className="ob ob-loading" role="status" aria-busy="true"><span className="visually-hidden">{common.loading}</span></div>;
  if (sitePages.has(location.path)) return <SitePageFor path={location.path} session={session} mail={mail} onSwitch={onSwitch} />;
  if (!knownPath(location.path)) return <NotFoundPage session={session} onSwitch={onSwitch} />;
  // The link from a reset email works signed in or not. Saving signs the
  // account out everywhere, so the log-in page comes next, with the address.
  // Like the log-in page, Wachtwoord vergeten? waits for the session: while
  // email is off, its form must not flash by.
  if (location.path === routes.forgot) return session === null ? loading : <ForgotPasswordPage api={api} mail={mail} />;
  if (location.path === routes.newPassword) return <NewPasswordPage api={api} done={email => {
    passwordChanged(email);
    signedOutHere();
    go(routes.login, true);
  }} />;
  // The pages the account page's emails link to, and the one after a delete (#17).
  if (location.path === routes.accountDeleted) return <DeletedPage mail={mail} />;
  // After a confirm, the session again: the account signed in here may be
  // another than the link's.
  if (location.path === routes.confirmEmail) return <ConfirmEmailPage api={api} signedInAs={signedIn ? session?.account?.email ?? null : null}
    confirmed={async () => { try { setSession(await api<Session>('/api/session')); } catch { /* the next focus looks again */ } }} />;
  if (location.path === routes.undoEmail) return <UndoEmailPage api={api} undone={signedOutHere} />;
  // The link in the sign-up email (#18): the new account carries on with the
  // product and the MCP answer it signed up with, also in another browser.
  if (location.path === routes.confirmAccount) return <ConfirmAccountPage api={api} done={next => {
    pendingPrompt.current = next.prompt ?? ''; setExpired(false); setSession(next);
    setMessage({ text: '', success: false });
    const lang: Lang = next.account?.language ?? location.lang;
    rememberLang(lang);
    go(next.mcp ? routes.connect : routes.home, true, lang);
  }} />;
  if (!signedIn) {
    const prompt = location.params.get('zoek')?.trim().slice(0, 300) ?? '';
    const mcp = location.params.get('mcp');
    const signup = location.path === routes.signup && !expired;
    // After signing up for MCP, the connect page comes next; otherwise the app opens where it was.
    // Signed in, the account's language wins: the next page opens in it.
    // Sign-up comes here after its code, or at once while email is off.
    const done = (next: Session) => {
      pendingPrompt.current = prompt; setExpired(false); setSession(next);
      const lang: Lang = next.account?.language ?? location.lang;
      // Signing in restored a deleted account (#17): the dashboard says so, in
      // the account's language, which the next page opens in.
      setMessage(next.restored ? { text: restoredText(next.restored, lang), success: true } : { text: '', success: false });
      rememberLang(lang);
      if (signup && mcp === '1') go(routes.connect, true, lang);
      else if (location.path === routes.authorize) go(routes.authorize + window.location.search, true, lang);
      else if (location.path === routes.connect || onAccount) go(location.path, true, lang);
      else go(routes.home, true, lang);
    };
    // Until the session is known, a signed-in visitor must not see a sign-in
    // page flash by, nor the homepage if they were signed in last time.
    if (session === null && (location.path !== routes.home || wasSignedIn())) return loading;
    if (location.path === routes.authorize) rememberAuthorize();
    // An app's sign-in starts with a code from the mail; the password is one tap away.
    if (location.path === routes.authorize && mail && !expired && !withPassword) return <CodeSignInPage api={api} done={done} withPassword={() => setWithPassword(true)} />;
    if (expired || location.path === routes.login || location.path === routes.connect || location.path === routes.authorize || onAccount) return <AuthPage key="login" api={api} mode="login" prompt={prompt} mcp={null} mail={mail} expired={expired} done={done} />;
    if (signup) return <AuthPage key="signup" api={api} mode="signup" prompt={prompt} mcp={mcp} mail={mail} done={done} />;
    if (location.path === routes.start) return <StartPage prompt={prompt} />;
    return <Landing session={session} api={api} />;
  }
  if (location.path === routes.connect) return <ConnectPage api={api} />;
  if (location.path === routes.authorize) return <ConsentPage api={api} accountLang={session?.account?.language} />;
  // The add box: under the rows on Producten, and on a dashboard without products,
  // where the heading asks the label's question, so the label is for screen readers only.
  const addBox = <><TrackBox id="dashboard-prompt" copy={t.next} showLabel={page === 'products'} examples={false} typing={nextIdeas} busy={working} submit={prompt => { if (page !== 'products') setPage('dashboard'); setAdding(prompt); notify(''); }} />
    {replaceable(dashboard) && <p className="watchlist-replaces">{t.nextReplaces(replaceable(dashboard)!.config.search.query)}</p>}</>;
  const addLabel = atLimit(dashboard) ? t.otherProduct : t.addProduct;
  // In the folded rail the labels are only hidden from view; screen readers still get them.
  const label = (text: string) => <span className="sidebar-label">{text}</span>;
  return <>
    <div className={'app-shell' + (collapsed ? ' is-collapsed' : '')}>
    <header className="app-header app-sidebar">
      <div className="sidebar-brand"><BrandTitle /></div>
      <button type="button" id="add-product" className="primary sidebar-add" title={addLabel} disabled={!dashboard || working || !online} onClick={event => startAdding(event.currentTarget)}>
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d={atLimit(dashboard) ? 'M4 8h13l-3-3 M20 16H7l3 3' : 'M12 5v14 M5 12h14'} /></svg>{label(addLabel)}
      </button>
      <nav className="main-nav" aria-label={t.mainNav}>{destinations.filter(destination => !hiddenFor(admin, destination.id)).map(destination => <Fragment key={destination.id}>
        {/* The admin pages come after a line and their own label; the folded rail keeps only the line. */}
        {adminPages.includes(destination.id) && destination.id === destinations.find(item => adminPages.includes(item.id))?.id && <span className="nav-group">{label(t.navAdmin)}</span>}
        <button type="button" className={barPages.includes(destination.id) ? undefined : 'nav-more'} title={t.nav[destination.id]} aria-current={!onAccount && (page === destination.id || page === 'product' && destination.id === 'products') ? 'page' : undefined} disabled={working} onClick={event => navigate(destination.id, event.currentTarget)}>
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d={destination.icon} /></svg>{label(t.nav[destination.id])}
        {destination.id === 'products' && fresh > 0 && <span className="nav-count"><span aria-hidden="true">{fresh}</span><span className="visually-hidden">{t.navNew(fresh)}</span></span>}
        {destination.id === 'negotiations' && waiting.items.length > 0 && <span className="nav-count"><span aria-hidden="true">{waiting.items.length}</span><span className="visually-hidden">, {negotiationsText.navWaiting(waiting.items.length)}</span></span>}
      </button></Fragment>)}
        {/* The phone's third tab; on a wider screen the account menu at the sidebar's foot has it. */}
        <button type="button" className="nav-profile" title={accountText.link} aria-current={onAccount || page === 'connections' ? 'page' : undefined} disabled={working} onClick={event => { if (onAccount) return; if (page === 'connections') cameFrom.current = connection; leaveTo(routes.account, event.currentTarget); }}>
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M12 12a4 4 0 1 0 0-8 4 4 0 0 0 0 8Z M4 21c1.3-3.8 4.3-5.6 8-5.6s6.7 1.8 8 5.6" /></svg>{label(accountText.link)}
        </button></nav>
      <div className="sidebar-foot">
        <button type="button" className="sidebar-collapse" aria-label={collapsed ? t.expandLabel : t.collapseLabel} title={collapsed ? t.expandLabel : t.collapseLabel} onClick={() => collapse(!collapsed)}>
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d={collapsed ? 'M4 4h16v16H4z M9 4v16 M13 9l3 3-3 3' : 'M4 4h16v16H4z M9 4v16 M16 9l-3 3 3 3'} /></svg>{label(t.collapse)}
        </button>
        {signedIn && <AppMenu account={session?.account} admin={admin} onAccount={onAccount || page === 'connections'} signOutShown={!!session?.required} unsaved={unsaved} working={working} openAccount={openAccount} signOut={signOut} switchLanguage={switchLanguage} leave={leaveTo}
          places={destinations.filter(destination => !barPages.includes(destination.id) && !hiddenFor(admin, destination.id)).map(destination => ({ id: destination.id, label: destination.id === 'negotiations' && waiting.items.length ? `${t.nav[destination.id]} (${waiting.items.length})` : t.nav[destination.id], current: !onAccount && page === destination.id, admin: adminPages.includes(destination.id) }))}
          goTo={(id, trigger) => navigate(id as Page, trigger)} />}
      </div>
    </header>
    <div className="app-sheet">
    <main ref={main} className={adding !== null ? 'add-page' : firstVisit ? 'first-page' : undefined}>
      {onAccount && session?.account ? <AccountPage api={api} account={session.account} admin={admin} mail={mail} heading={heading} setDirty={setDirty} roleLost={roleLost} deleted={email => { accountDeleted(email); signedOutHere(); go(routes.accountDeleted, true); }}
        telegram={telegramReady && <TelegramCard row api={api} admin={admin} ready online={online} working={working} unsaved={false} refresh={refresh} />} signOut={session.required ? signOut : undefined} signOutOff={working || dirty}
        connections={admin && <ConnectionRows badges={connectionBadges} working={working} open={openConnection} />} /> : <>
      {page === 'connections' && <button type="button" id="back-profile" className="secondary back-link" disabled={working} onClick={event => { cameFrom.current = connection; leaveTo(routes.account, event.currentTarget); }}><span aria-hidden="true">←</span> {t.backProfile}</button>}
      {(editor || adding !== null || page === 'product') && <button type="button" id="back-dashboard" className="secondary back-link" disabled={working} onClick={event => navigate(adding !== null || editor && page === 'product' ? page : 'products', event.currentTarget)}><span aria-hidden="true">←</span> {adding !== null && page === 'dashboard' ? t.backDashboard : editor && product ? t.backTo(product.config.search.query) : t.backProducts}</button>}
      {!firstVisit && <div className={'page-heading' + (onDashboard ? ' is-dashboard' : '')}><div>
        {adding === null && (editor || page !== 'dashboard' && page !== 'price-checker' && page !== 'negotiations' && page !== 'product') && <p className="context-label">{editor ? t.context.editor : page === 'products' ? t.context.products : page === 'users' || page === 'scrapers' || page === 'deal-rules' ? t.context[page] : t.context.connections}</p>}
        {/* The dashboard's own head is the product and its figures; its title is for screen readers. */}
        <h2 id="page-title" ref={heading} tabIndex={-1} className={onDashboard ? 'visually-hidden' : undefined}>{adding !== null ? t.titles.adding : editor ? editor.config.search.query : page === 'dashboard' ? t.nav.dashboard : page === 'product' ? product?.config.search.query ?? t.productGone : page === 'connections' ? t[connection].title : t.titles[page]}</h2>
        {adding === null && !onDashboard && <p className="muted">{editor ? t.subtitles.editor : page === 'dashboard' ? null : page === 'product' ? product && `${format.priceRule(product.config)} · ${format.area(product.config)}` : page === 'connections' ? t[connection].text : t.subtitles[page]}</p>}
      </div><div className="heading-actions">{adding === null && !editor && product && <button type="button" className="secondary" disabled={working || !online} onClick={() => void watchAction(product.id, 'edit')}>{t.editProduct}</button>}{attempted && (!online || stale) && <span id="connection" className="connection" role="status">{!online ? t.offline : t.changedElsewhere}</span>}
      </div></div>}
      {firstVisit && attempted && !online && <p id="connection" className="connection" role="status">{t.offline}</p>}
      <div id="message" className={message.success ? 'success' : undefined} role={message.success ? 'status' : 'alert'} hidden={!message.text}>{message.text}</div>
      {swap && !editor && adding === null && (page === 'dashboard' || page === 'products') && <div id="swap-feedback" className="archive-feedback" role="status">
        <span>{dashboardText.swapped(swap.to.query, swap.to.max !== null ? format.euro(swap.to.max * 100) : undefined, swap.from.query)}</span>
        <button type="button" id="undo-swap" className="secondary" disabled={working || !online} onClick={undoSwap}>{dashboardText.undo}</button>
      </div>}
      {!dashboard && !online && <p role="status" className="field-note">{t.connecting}</p>}
      {adding !== null && dashboard ? <AddProduct api={api} data={dashboard} prompt={adding} working={working} online={online} setDirty={setDirty} create={create} />
      : editor ? <Editor key={editor.id} api={api} admin={admin} initialTab={editorTab} view={editor} isNew={false} runtime={runtime} missing={missing} working={working} online={online} telegramReady={!!telegramReady} dirty={dirty} setDirty={setDirty} setBuyDirty={setBuyDirty} roleLost={roleLost} save={save} notify={notify} link={<TelegramCard api={api} admin={admin} ready={!!telegramReady} online={online} working={working} unsaved={dirty} product={editor.config} refresh={refresh} />}
        reload={() => void task(async () => { setEditor(await api<SettingsView>(watchPath(editor.id))); setDirty(false); notify(t.settingsLoaded, true); await refresh(); })}
        monitor={() => void task(async () => {
          const action = runtime?.monitor_enabled ? 'pause' : 'start';
          setEditor(await api<SettingsView>(watchPath(editor.id) + '/monitor', 'POST', { action, revision: editor.revision })); setDirty(false);
          notify(action === 'start' ? t.productActive : t.productPaused, true); await refresh();
        })}
        check={() => void task(async () => { await api(watchPath(editor.id) + '/check', 'POST', {}); notify(t.editorCheckQueued, true); await refresh(); })}
        resume={() => void task(async () => { const result = await api<{ status: string }>('/api/resume', 'POST', {}); notify(t.resumed(result.status), true); await refresh(); })}
      /> : firstVisit && dashboard ? <FirstProduct api={api} data={dashboard} working={working} online={online} heading={heading} ideas={nextIdeas} create={create} />
      : page === 'dashboard' ? <>
        {askTelegram ? <TelegramCard key="ask" prompt={closeAsk} api={api} admin={admin} ready={!!telegramReady} online={online} working={working} unsaved={false} product={askTelegram} refresh={refresh} />
        : nudged && <TelegramCard key="nudge" nudge api={api} admin={admin} ready={!!telegramReady} online={online} working={working} unsaved={false} product={nudged.config} refresh={refresh} />}
        {admin && <div className="neg-cards">
          <WaitingCard api={api} waiting={waiting.items} reload={waiting.reload} openAll={() => { setNegotiationID(null); setPage('negotiations'); }} open={id => { setNegotiationID(id); setPage('negotiations'); }} />
          <PickupsCard api={api} pickups={pickups.items} online={online} reload={() => { pickups.reload(); waiting.reload(); }} open={id => { setNegotiationID(id); setPage('negotiations'); }} />
        </div>}
        <Overview api={api} data={dashboard} snapshots={snapshots} visit={visit} online={online} working={working} selectedID={overviewWatchID} select={setOverviewWatchID} action={watchAction} refresh={() => void task(refresh)} saveMax={saveMax} />
      </>
      : page === 'products' ? <>
        <Products data={dashboard} snapshots={snapshots} visit={visit} working={working} online={online} action={watchAction} archive={archive} add={addBox} undo={() => void task(async () => {
          if (!archive) return;
          await api(watchPath(archive.id) + '/restore', 'POST', { revision: archive.revision }); setArchive(null); await refresh(); notify(t.restored(archive.query), true);
        })} />
      </> : page === 'product' ? product ? <ProductPage api={api} watch={product} snapshots={snapshots} online={online} view={productView} />
        : !dashboard && <p className="empty-note">{t.waitingProducts}</p>
      : page === 'price-checker' ? <PriceChecker api={api} data={dashboard} online={online} />
      : page === 'negotiations' ? admin && <NegotiationsPage api={api} online={online} selected={negotiationID} select={setNegotiationID} changed={() => { waiting.reload(); pickups.reload(); }} />
      : page === 'users' ? admin && <Users api={api} me={session?.account?.email ?? ''} online={online} mail={mail} session={session} />
      : page === 'scrapers' ? admin && <Scrapers api={api} online={online} session={session} roleLost={roleLost} />
      : page === 'deal-rules' ? admin && <DealRules api={api} online={online} session={session} roleLost={roleLost} />
      : admin && <div id={`shared-${connection}`} className="connections-page">
        {connection === 'telegram' ? <div id="telegram-dashboard-host"><Telegram info={dashboard?.telegram ?? null} draft={telegramDraft} change={setTelegramDraft} api={api} task={task} working={working} online={online} ready={!!telegramReady} refresh={refresh} /></div>
          : dashboard && (connection === 'ai' ? <AI api={api} telegramReady={!!telegramReady} heading={false} /> : <><MarktplaatsSession api={api} answer={mpSession} change={setMpSession} failed={mpSessionFailed} retry={retryMpSession} /><Messaging api={api} /></>)}
      </div>}
      </>}
    </main>
    </div>
    </div>
    <dialog ref={leaveDialog} id="leave-dialog" aria-labelledby="leave-title" aria-describedby="leave-description" onCancel={event => { event.preventDefault(); keepEditing(); }}>
      <h2 id="leave-title">{t.leave.title}</h2><p id="leave-description">{t.leave.description}</p>
      <div className="button-group"><button type="button" className="primary" autoFocus onClick={keepEditing}>{t.leave.keep}</button><button type="button" className="secondary" onClick={discard}>{t.leave.discard}</button></div>
    </dialog>
  </>;
}
