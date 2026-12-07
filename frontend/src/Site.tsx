import { useEffect, useRef, useState, type ReactNode } from 'react';
import { useLang, useT, type Lang, type Messages } from './i18n';
import { LanguageSwitch } from './LanguageSwitch';
import { Brand } from './Lookout';
import { linkTo, navigatedInApp, routes, scrollToHash, useLocation } from './router';
import type { Session } from './types';

// The header and footer of the homepage and of the pages behind the footer
// links, and SitePage, the layout of those pages: a reading column between
// the header and the footer.

type GlyphName = 'no' | 'plus' | 'menu';
const iconPaths: Record<GlyphName, ReactNode> = {
  no: <path d="M7 7l10 10 M17 7L7 17" />,
  plus: <path d="M12 5v14 M5 12h14" />,
  menu: <path d="M4 7h16 M4 12h16 M4 17h16" />,
};
export const Glyph = ({ name }: { name: GlyphName }) => <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">{iconPaths[name]}</svg>;

// A link to a page of the app, named by its Dutch path, maybe with a #section.
type LinkName = keyof Messages['landing']['links'];
type SiteLink = [LinkName, string];
const tips: SiteLink = ['tips', routes.tips];
const contact: SiteLink = ['contact', routes.contact];
const agents: SiteLink = ['agents', routes.agents];
// Signed in, the address of the homepage opens the dashboard, so its sections aren't linked.
const homeSections = (signedIn: boolean): SiteLink[] => signedIn ? [] : [['how', '/#hoe-het-werkt'], ['faq', '/#veelgestelde-vragen']];

const isSignedIn = (session: Session | null) => session?.authenticated === true;

// Whether the visitor was signed in when the app last knew. Until the session
// is known, the header keeps room for those buttons, so nothing moves when it
// arrives. Only a guess for the layout: it never shows or allows anything.
const signedInKey = 'signed-in';
export function rememberSignedIn(signedIn: boolean) {
  try { window.localStorage.setItem(signedInKey, signedIn ? '1' : '0'); } catch { /* no storage: guess signed out */ }
}
export function wasSignedIn() {
  try { return window.localStorage.getItem(signedInKey) === '1'; } catch { return false; }
}
// Signed in or not: what the session says, or until it does, the guess.
export const signedInOrGuess = (session: Session | null) => session === null ? wasSignedIn() : isSignedIn(session);
// A link that holds the place of one the visitor will see once the session is
// known: the same shape, but invisible, and no link at all until then.
export const linkOrPlaceholder = (known: boolean, to: string, className: string) => known
  ? { className, ...linkTo(to) }
  : { className: className + ' is-placeholder', 'aria-hidden': true as const, inert: true };

// Signed in, the language switch saves the choice on the account first.
type Switch = { onSwitch?: (lang: Lang) => Promise<void> | void };

// A menu behind a button, on the homepage and for the account in the app.
// Escape closes it, and gives the button its focus back if the focus was in
// the menu. A tap or click outside the menu and its button closes it, and so
// does moving the focus out of them, so an open menu never hides the focus.
export function useMenu<Panel extends HTMLElement>() {
  const [open, setOpen] = useState(false);
  const button = useRef<HTMLButtonElement>(null);
  const panel = useRef<Panel>(null);
  useEffect(() => {
    if (!open) return;
    const inside = (target: EventTarget | null) => !!target && (!!panel.current?.contains(target as Node) || !!button.current?.contains(target as Node));
    const key = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.defaultPrevented) return;
      const focus = document.activeElement;
      setOpen(false);
      if (!focus || focus === document.body || inside(focus)) button.current?.focus();
    };
    const outside = (event: Event) => { if (!inside(event.target)) setOpen(false); };
    document.addEventListener('keydown', key);
    document.addEventListener('pointerdown', outside);
    document.addEventListener('focusin', outside);
    return () => { document.removeEventListener('keydown', key); document.removeEventListener('pointerdown', outside); document.removeEventListener('focusin', outside); };
  }, [open]);
  return { open, setOpen, button, panel };
}

export function SiteHeader({ session, onSwitch }: { session: Session | null } & Switch) {
  const { landing: t, site } = useT();
  const location = useLocation();
  const { open: menu, setOpen: setMenu, button, panel } = useMenu<HTMLElement>();
  // The menu comes before its button in the page, so the focus goes to its
  // first link once it shows, however it was opened: a screen reader's
  // double-tap is a click like a mouse's. After a tap no focus ring shows.
  const focusFirst = useRef(false);
  useEffect(() => {
    if (!menu || !focusFirst.current) return;
    focusFirst.current = false;
    panel.current?.querySelector<HTMLElement>('a')?.focus();
  }, [menu, panel]);
  const [scrolled, setScrolled] = useState(false);
  // The header turns into the floating pill as soon as the page leaves the top.
  useEffect(() => {
    const check = () => setScrolled(window.scrollY > 4);
    check();
    window.addEventListener('scroll', check, { passive: true });
    return () => window.removeEventListener('scroll', check);
  }, []);
  const known = session !== null;
  const signedIn = signedInOrGuess(session);
  const signedOut = !signedIn && (!known || session.required === true);
  const [how, faq] = homeSections(signedIn);
  const nav = [how, tips, faq, agents].filter(Boolean);
  return <header className={'landing-header' + (scrolled ? ' is-scrolled' : '')}>
    <Brand {...linkTo(routes.home)} />
    <nav ref={panel} id="landing-menu" className={'landing-nav' + (menu ? ' is-open' : '')} aria-label={t.menu} onClick={event => { if ((event.target as HTMLElement).closest('a')) setMenu(false); }}>
      {nav.map(([name, to]) => <a key={to} {...linkTo(to)} aria-current={location.path === to ? 'page' : undefined}>{t.links[name]}</a>)}
      {/* On a phone the switch moves into the menu, */}
      <LanguageSwitch className="public-switch is-menu" onSwitch={onSwitch} />
      {/* and so does Gratis starten, as its last item (#35). Only in the open menu, so the page has one such link. */}
      {menu && signedOut && known && <a className="landing-menu-cta" {...linkTo(routes.start)}>{t.start}</a>}
    </nav>
    <div className="landing-actions">
      <LanguageSwitch className="public-switch is-header" onSwitch={onSwitch} />
      {signedOut && <a {...linkOrPlaceholder(known, routes.login, 'landing-login')}>{t.login}</a>}
      {signedOut && <a {...linkOrPlaceholder(known, routes.start, 'landing-cta')}>{t.start}</a>}
      {/* On a phone the button shows the short label; its name stays the long one. */}
      {signedIn && <a {...linkOrPlaceholder(known, routes.home, 'landing-cta is-always')} aria-label={known ? site.toDashboard : undefined}><span className="cta-long" aria-hidden="true">{site.toDashboard}</span><span className="cta-short" aria-hidden="true">{site.toDashboardShort}</span></a>}
      <button ref={button} type="button" className="landing-menu-button" aria-expanded={menu} aria-controls="landing-menu" aria-label={t.menu} onClick={() => {
        focusFirst.current = !menu;
        setMenu(!menu);
      }}><Glyph name={menu ? 'no' : 'menu'} /></button>
    </div>
  </header>;
}

export function SiteFooter({ session, onSwitch }: { session: Session | null } & Switch) {
  const { landing: t, site } = useT();
  const signedIn = signedInOrGuess(session);
  // Signed in, the first column leads back to the dashboard instead of the
  // homepage's sections, so the footer keeps its shape.
  const columns: [keyof Messages['landing']['columns'], ReactNode[]][] = [
    ['product', [...(signedIn ? [<a key="home" {...linkTo(routes.home)}>{site.toDashboardShort}</a>] : homeSections(false).map(([name, to]) => <a key={to} {...linkTo(to)}>{t.links[name]}</a>)), <a key="agents" {...linkTo(routes.agents)}>{t.links.agents}</a>]],
    ['help', [tips, contact].map(([name, to]) => <a key={to} {...linkTo(to)}>{t.links[name]}</a>)],
    ['legal', ([['privacy', routes.privacy], ['terms', routes.terms]] as SiteLink[]).map(([name, to]) => <a key={to} {...linkTo(to)}>{t.links[name]}</a>)],
  ];
  return <footer className="landing-footer">
    <div className="footer-top">
      <div className="footer-brand">
        <p>{t.footerText}</p>
      </div>
      {columns.map(([column, links]) => <nav key={column} className="footer-col" aria-label={t.columns[column]}>
        <h3>{t.columns[column]}</h3>
        <ul>{links.map((link, index) => <li key={index}>{link}</li>)}</ul>
      </nav>)}
    </div>
    <div className="footer-bottom">
      <p>{t.copyright(new Date().getFullYear())}</p>
      <LanguageSwitch names className="footer-languages" onSwitch={onSwitch} />
    </div>
  </footer>;
}

// i18n-ignore: the app's name
const appName = 'Marktplaats Monitor';
// Names the browser tab after the page, and gives the name back when it closes.
export function useTitle(title: string) {
  useEffect(() => {
    document.title = `${title} · ${appName}`;
    return () => { document.title = appName; };
  }, [title]);
}

// A page behind the footer links: the homepage's header, one reading column
// with the h1 and the text, and the footer.
export function SitePage({ session, onSwitch, title, tabTitle = title, lead, className = '', children }: {
  session: Session | null; title: string; tabTitle?: string; lead?: ReactNode; className?: string; children: ReactNode;
} & Switch) {
  const lang = useLang();
  useTitle(tabTitle);
  const heading = useRef<HTMLHeadingElement>(null);
  // Arriving from another page without a reload, focus starts at the heading,
  // as it would after a page load.
  useEffect(() => {
    if (!scrollToHash() && navigatedInApp()) heading.current?.focus({ preventScroll: true });
  }, [title]);
  return <div className="landing site" lang={lang}>
    <SiteHeader session={session} onSwitch={onSwitch} />
    <main className="site-main">
      <article className={('site-page ' + className).trim()}>
        <h1 ref={heading} tabIndex={-1}>{title}</h1>
        {lead}
        {children}
      </article>
    </main>
    <SiteFooter session={session} onSwitch={onSwitch} />
  </div>;
}
