import { Fragment, type MouseEvent } from 'react';
import { useT, type Lang } from './i18n';
import { LanguageSwitch } from './LanguageSwitch';
import { pathIn, routes } from './router';
import { Glyph, useMenu } from './Site';
import type { Account } from './types';

// The account menu (#35), at the foot of the sidebar; on phones it's the
// header's menu button. It holds the email address (and Beheerder for an
// admin), Account, Uitloggen, the language and the site's own pages, which
// used to be the app's footer. With unsaved changes Uitloggen is off, and the
// menu says why in words: a phone never shows a title. The menu is only in the
// page while it's open. Its items close it, and the leave-changes dialog gives
// the focus back to the menu button, since the item that opened it is gone by
// then. On phones it also holds the pages that don't fit the three-tab
// bottom bar (places): style.css shows them only there, since the sidebar
// already lists every page.
export function AppMenu({ account, admin, onAccount, signOutShown, unsaved, working, openAccount, signOut, switchLanguage, leave, places, goTo }: {
  account: Account | null | undefined; admin: boolean; onAccount: boolean; signOutShown: boolean; unsaved: boolean; working: boolean;
  openAccount: (event: MouseEvent<HTMLAnchorElement>, trigger?: HTMLElement) => void; signOut: () => void; switchLanguage: (lang: Lang) => Promise<void>;
  leave: (to: string, trigger: HTMLElement) => void;
  places: { id: string; label: string; current: boolean; admin?: boolean }[]; goTo: (id: string, trigger: HTMLButtonElement) => void;
}) {
  const { app: t, account: accountText, landing, site } = useT();
  const { open, setOpen, button, panel } = useMenu<HTMLDivElement>();
  const pages: [string, string][] = [[landing.links.tips, routes.tips], [landing.links.contact, routes.contact], [landing.links.privacy, routes.privacy], [site.termsShort, routes.terms]];
  const openPage = (to: string) => (event: MouseEvent<HTMLAnchorElement>) => {
    if (event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    setOpen(false);
    if (button.current) leave(to, button.current);
  };
  return <div className="app-menu-wrap">
    <button ref={button} type="button" className="app-menu-button" aria-expanded={open} aria-controls={open ? 'app-menu' : undefined} aria-label={account ? t.accountMenu(account.email, admin ? t.adminRole : undefined) : t.menu} title={account?.email} onClick={() => setOpen(!open)}>
      <span className="app-menu-glyph"><Glyph name={open ? 'no' : 'menu'} /></span>
      <svg className="app-menu-person" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M12 12a4 4 0 1 0 0-8 4 4 0 0 0 0 8Z M4.5 20c1.4-3.2 4.2-4.8 7.5-4.8s6.1 1.6 7.5 4.8" /></svg>
      {account && <span className="app-menu-label sidebar-label"><span className="app-menu-email">{account.email}</span>{admin && <span className="app-menu-role">{t.adminRole}</span>}</span>}
      <svg className="app-menu-chevron sidebar-label" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true"><path d="M8 9.5l4-4 4 4 M8 14.5l4 4 4-4" /></svg>
    </button>
    {open && <div ref={panel} id="app-menu" className="app-menu">
      {account && <p className="app-menu-who"><span className="app-menu-email">{account.email}</span>{admin && <span className="app-menu-role">{t.adminRole}</span>}</p>}
      {places.length > 0 && <div className="app-menu-places">{places.map((place, i) => <Fragment key={place.id}>
        {place.admin && !places.slice(0, i).some(other => other.admin) && <p className="app-menu-group">{t.navAdmin}</p>}
        <button type="button" className="app-menu-item" aria-current={place.current ? 'page' : undefined} disabled={working} onClick={() => { setOpen(false); if (place.current) button.current?.focus(); else if (button.current) goTo(place.id, button.current); }}>{place.label}</button></Fragment>)}</div>}
      {account && <a className="app-menu-item" href={pathIn(routes.account)} aria-current={onAccount ? 'page' : undefined} onClick={event => { setOpen(false); openAccount(event, button.current ?? undefined); }}>{accountText.link}</a>}
      {signOutShown && <button type="button" className="app-menu-item" disabled={working || unsaved} aria-describedby={unsaved ? 'app-menu-unsaved' : undefined} onClick={() => { setOpen(false); signOut(); }}>{t.signOut}</button>}
      {signOutShown && unsaved && <p id="app-menu-unsaved" className="app-menu-note">{t.saveFirst}</p>}
      <LanguageSwitch className="public-switch app-menu-languages" onSwitch={lang => { setOpen(false); button.current?.focus(); return switchLanguage(lang); }} />
      <nav className="app-menu-pages" aria-label={site.appFooter}><ul>{pages.map(([label, to]) => <li key={to}><a href={pathIn(to)} onClick={openPage(to)}>{label}</a></li>)}</ul></nav>
    </div>}
  </div>;
}
