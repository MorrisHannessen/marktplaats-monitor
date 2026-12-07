import { useEffect, useState } from 'react';
import type { Lang } from './i18n';

// The sign-up and connect pages, the account pages, and the pages behind the footer links, have
// their own addresses; the Go server serves the same app shell on each of them
// (appPages in internal/web/pages.go). Any other address gets the 404 page.
// Components always name a page by its Dutch path; go() and linkTo() turn that
// into the address in the page's language: Dutch at the root, English under /en/.
export const routes = {
  home: '/', start: '/starten', signup: '/account-maken', login: '/inloggen', connect: '/koppelen',
  tips: '/tips-tegen-oplichting', contact: '/contact', privacy: '/privacy', terms: '/voorwaarden',
  // Password reset by email (#16), and the account page with the pages its emails link to (#17).
  forgot: '/wachtwoord-vergeten', newPassword: '/nieuw-wachtwoord', account: '/account',
  accountDeleted: '/account-verwijderd', confirmEmail: '/e-mail-bevestigen', undoEmail: '/e-mail-terugzetten',
  // The link in the sign-up email (#18).
  confirmAccount: '/account-bevestigen',
  // Toestaan for an app that signs in with OAuth, such as Claude (#33).
  authorize: '/oauth/authorize',
  // Using the app through an AI agent (#33).
  agents: '/ai-agents',
} as const;
// The pages anyone can read, signed in or not.
export const sitePages = new Set<string>([routes.tips, routes.contact, routes.privacy, routes.terms, routes.agents]);
export const knownPath = (path: string) => (Object.values(routes) as string[]).includes(path);

const english: Record<string, string> = {
  '/': '/en/', '/starten': '/en/start', '/account-maken': '/en/sign-up', '/inloggen': '/en/log-in', '/koppelen': '/en/connect',
  '/tips-tegen-oplichting': '/en/scam-tips', '/contact': '/en/contact', '/privacy': '/en/privacy', '/voorwaarden': '/en/terms',
  '/wachtwoord-vergeten': '/en/forgot-password', '/nieuw-wachtwoord': '/en/new-password', '/account': '/en/account',
  '/account-verwijderd': '/en/account-deleted', '/e-mail-bevestigen': '/en/confirm-email', '/e-mail-terugzetten': '/en/undo-email',
  '/account-bevestigen': '/en/confirm-account', '/oauth/authorize': '/en/oauth/authorize', '/ai-agents': '/en/ai-agents',
};
const dutch: Record<string, string> = Object.fromEntries(Object.entries(english).map(([nl, en]) => [en, nl]));

// The language of an address, and the Dutch path of its page. An address
// under /en/ that isn't a page is English too; its path is no page either.
export function pageOf(pathname: string): { lang: Lang; path: string } {
  if (pathname in dutch) return { lang: 'en', path: dutch[pathname] };
  if (pathname === '/en') return { lang: 'en', path: '/' };
  return { lang: pathname.startsWith('/en/') ? 'en' : 'nl', path: pathname };
}

// The language of the page that is open now.
export const currentLang = (): Lang => pageOf(window.location.pathname).lang;

// The address of a Dutch path (with or without a query) in lang.
export function pathIn(to: string, lang: Lang = currentLang()) {
  if (lang === 'nl') return to;
  const at = to.search(/[?#]/);
  const path = at < 0 ? to : to.slice(0, at);
  return (english[path] ?? path) + (at < 0 ? '' : to.slice(at));
}

export interface Location { path: string; lang: Lang; params: URLSearchParams }
const read = (): Location => {
  shown = shownAddress(); shownIndex = entryIndex();
  return { ...pageOf(window.location.pathname), params: new URLSearchParams(window.location.search) };
};
const changed = 'app:navigate';
// The address the app shows and its entry's place in the history: set where
// it reads the address, and on go().
let shown = '';
let shownIndex: number | null = null;
// Whether this page load has moved to another page without a reload yet. A
// page then moves focus to its heading, as a real page load would reset it.
let moved = false;
export const navigatedInApp = () => moved;
// For tests, which render many apps in one page load.
export const resetNavigation = () => { moved = false; passing = null; undoing = null; };

// Back and Forward (#127) while a form has unsaved changes: the move is
// undone and a blocker asks first. Each entry go() makes carries its place
// in the history, so the move is undone, and redone on leave(), by going
// that many entries back or forward: the history keeps its order. An entry
// without one (made outside go) gets the page shown pushed back instead.
// The page shown is compared without its #section, so a section is no move.
// The blocker gets the address moved to, as a Dutch path with its query and
// section, its language, and leave(); it returns true to stay.
const shownAddress = () => window.location.pathname + window.location.search;
const entryIndex = (): number | null => {
  const index: unknown = window.history.state?.entry;
  return typeof index === 'number' ? index : null;
};
const entryState = (index: number) => ({ ...(window.history.state ?? {}), entry: index });
type Blocker = (to: string, lang: Lang, leave: () => void) => boolean;
let blocker: Blocker | null = null;
export function blockLeaving(b: Blocker) {
  blocker = b;
  return () => { if (blocker === b) blocker = null; };
}
// The entry leave() is going to: the popstate that lands there goes ahead.
let passing: number | null = null;
// The entry an undo is going back to: popstates on the way just head there.
let undoing: number | null = null;
// One listener for the whole page load, added with the first useLocation and
// never removed: the history outlives any one component.
let listening = false;
function popped() {
  const address = shownAddress();
  // An entry without a place is a #section link the browser followed: one
  // further than the page it came from.
  if (entryIndex() === null) window.history.replaceState(entryState((shownIndex ?? 0) + 1), '');
  const index = entryIndex()!;
  if (undoing !== null) {
    if (index !== undoing) window.history.go(undoing - index);
    else undoing = null;
    return;
  }
  const through = passing === index;
  passing = null;
  if (!through && blocker && address !== shown) {
    const { path, lang } = pageOf(window.location.pathname);
    const to = path + window.location.search + window.location.hash;
    const delta = shownIndex !== null ? index - shownIndex : 0;
    // From wherever the history is by then: another Back may have moved it.
    const leave = () => {
      const from = entryIndex();
      if (delta && from !== null && from !== index) { passing = index; window.history.go(index - from); } else go(to, false, lang);
    };
    if (blocker(to, lang, leave)) {
      // The popstate this causes is back on the page shown, and changes nothing.
      if (delta) { undoing = shownIndex; window.history.go(-delta); }
      else { window.history.pushState(entryState(index + 1), '', shown); shownIndex = index + 1; }
      return;
    }
  }
  shown = address; shownIndex = index;
  window.dispatchEvent(new window.Event(changed));
}
// Replaces the address without moving, such as to drop a query once read.
export function replaceAddress(to: string) {
  window.history.replaceState(window.history.state, '', to);
  shown = shownAddress();
}

export function useLocation() {
  const [location, setLocation] = useState(read);
  useEffect(() => {
    const update = () => setLocation(read());
    if (!listening) { window.addEventListener('popstate', popped); listening = true; }
    // The entry the page loaded on gets a place too.
    if (entryIndex() === null) window.history.replaceState(entryState(0), '');
    shownIndex = entryIndex();
    window.addEventListener(changed, update);
    return () => window.removeEventListener(changed, update);
  }, []);
  return location;
}

// Moves to another page without a reload. Replace is for redirects, so Back skips them.
// to is a Dutch path; lang picks the language, by default the current one.
// A #section at the end of to scrolls to that section: on this page straight
// away, on another one once it has rendered (scrollToHash).
export function go(to: string, replace = false, lang: Lang = currentLang()) {
  to = pathIn(to, lang);
  const at = to.indexOf('#');
  const page = at < 0 ? to : to.slice(0, at), hash = at < 0 ? '' : to.slice(at);
  if (page === window.location.pathname + window.location.search) {
    // The same page: only the section changes, or the page goes back to its top.
    if (hash !== window.location.hash) { move(to, replace); shownIndex = entryIndex(); }
    if (!scrollToHash() && window.scrollY) window.scrollTo(0, 0);
    return;
  }
  move(to, replace);
  shown = shownAddress(); shownIndex = entryIndex();
  moved = true;
  window.dispatchEvent(new window.Event(changed));
  if (window.scrollY) window.scrollTo(0, 0);
}

// A new entry is one place further in the history; a replaced one keeps its place.
function move(to: string, replace: boolean) {
  const index = entryIndex() ?? shownIndex ?? 0;
  if (replace) window.history.replaceState(entryState(index), '', to);
  else window.history.pushState({ entry: index + 1 }, '', to);
}

// Scrolls to the section the address names (/privacy#cookies), which only
// exists once the page has rendered. Returns whether there was one.
export function scrollToHash() {
  const id = decodeURIComponent(window.location.hash.slice(1));
  const target = id ? document.getElementById(id) : null;
  target?.scrollIntoView?.({ block: 'start' });
  return !!target;
}

// A page address with the product typed on the homepage carried along.
export function withPrompt(path: string, prompt: string, extra: Record<string, string> = {}) {
  const params = new URLSearchParams(extra);
  if (prompt) params.set('zoek', prompt);
  const query = params.toString();
  return query ? `${path}?${query}` : path;
}

// Link props for an in-app address (a Dutch path): a real href in the current
// language, but no page reload on a plain click.
export function linkTo(to: string) {
  return {
    href: pathIn(to),
    onClick(event: { button: number; metaKey: boolean; ctrlKey: boolean; shiftKey: boolean; altKey: boolean; preventDefault(): void }) {
      if (event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
      event.preventDefault(); go(to);
    },
  };
}
