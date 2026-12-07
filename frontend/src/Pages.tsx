import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { Doodle } from './doodles';
import { localeOf, useLang, useT, type Lang } from './i18n';
import type { Legal, Parts } from './i18n/site';
import { linkTo, pathIn, routes, useLocation } from './router';
import { linkOrPlaceholder, signedInOrGuess, SitePage } from './Site';
import { dates, factIn, site, type Fact } from './facts';
import { AgentsPage } from './AgentsPage';
import type { Session } from './types';

// The pages behind the footer links: Tips tegen oplichting, Contact,
// Privacybeleid, Algemene voorwaarden, and the 404 page. Their texts are in
// i18n/site.tsx; facts such as who runs the service come from facts.ts.

// mail is false while the server sends no email (Contact then leaves out the
// reset link, which can't go out).
type PageProps = { session: Session | null; mail?: boolean; onSwitch?: (lang: Lang) => Promise<void> | void };

// The pieces the texts are built from (see Parts in i18n/site.tsx). They are
// components, so they stay the same between renders.
function useParts(): Parts {
  const lang = useLang();
  const { site: t } = useT();
  const { path } = useLocation();
  return useMemo(() => {
    const F = ({ k }: { k: Fact }) => {
      const value = factIn(k, lang);
      if (!value) return <mark className="site-placeholder">{t.placeholders[k]}</mark>;
      if ((dates as readonly Fact[]).includes(k)) return <>{new Date(value + 'T12:00:00').toLocaleDateString(localeOf(lang), { day: 'numeric', month: 'long', year: 'numeric' })}</>;
      return <>{value}</>;
    };
    return {
      F,
      Mail: () => <a href={`mailto:${site.email}`}><F k="email" /></a>,
      Out: ({ href, children }) => <a href={href} target="_blank" rel="noreferrer">{children}</a>,
      Page: ({ to, children }) => <a {...linkTo(to)}>{children}</a>,
      Who: () => <><F k="name" />, <F k="address" />{site.kvkNone ? null : <>, {t.kvk} <F k="kvk" /></>}</>,
      Dutch: ({ children }) => <a href={pathIn(path, 'nl')} hrefLang="nl" lang="nl">{children}</a>,
    };
  }, [lang, t, path]);
}

// The button at the end of a page: start for visitors, the dashboard for
// users. Until the session is known, the button the visitor saw last time
// holds its place.
function NextStep({ session, home = false }: { session: Session | null; home?: boolean }) {
  const { site: t, landing } = useT();
  const known = session !== null;
  if (signedInOrGuess(session)) return <a {...linkOrPlaceholder(known, routes.home, 'site-button')}>{t.toDashboard}</a>;
  if (home) return <a className="site-button" {...linkTo(routes.home)}>{t.toHome}</a>;
  return <a {...linkOrPlaceholder(known, routes.start, 'site-button')}>{landing.start}</a>;
}

/* ---------- the two legal pages ---------- */

function LegalPage({ session, onSwitch, legal }: PageProps & { legal: Legal }) {
  const { site: t } = useT();
  const parts = useParts();
  const { F } = parts;
  return <SitePage session={session} onSwitch={onSwitch} title={legal.title} className="site-legal" lead={<>
    <p className="site-version">{t.legal.version(legal.version, <F k={legal.date} />)}</p>
    {t.legal.translation && <p className="site-version">{t.legal.translation(parts)}</p>}
  </>}>
    <section className="site-summary" aria-labelledby="in-het-kort">
      <h2 id="in-het-kort">{t.legal.summary}</h2>
      <ul>{legal.summary.map((line, index) => <li key={index}>{line}</li>)}</ul>
    </section>
    <nav className="site-toc" aria-labelledby="op-deze-pagina">
      <h2 id="op-deze-pagina">{t.legal.toc}</h2>
      <ol>{legal.sections.map(section => <li key={section.id}><a href={'#' + section.id}>{section.title}</a></li>)}</ol>
    </nav>
    {legal.sections.map((section, index) => <section key={section.id} aria-labelledby={section.id}>
      <h2 id={section.id}>{index + 1}. {section.title}</h2>
      {section.body}
    </section>)}
  </SitePage>;
}

export function PrivacyPage(props: PageProps) {
  const parts = useParts();
  return <LegalPage {...props} legal={useT().site.privacy(parts)} />;
}

export function TermsPage(props: PageProps) {
  const parts = useParts();
  return <LegalPage {...props} legal={useT().site.terms(parts)} />;
}

/* ---------- Tips tegen oplichting ---------- */

export function TipsPage({ session, onSwitch }: PageProps) {
  const t = useT().site.tips(useParts());
  return <SitePage session={session} onSwitch={onSwitch} title={t.title} className="site-tips" lead={<p className="site-lead">{t.lead}</p>}>
    <p>{t.intro}</p>
    <h2 id="tekens">{t.signsTitle}</h2>
    <ul className="site-signs">{t.signs.map(([doodle, sign, text]) => <li key={doodle}>
      <Doodle name={doodle} />
      <div><h3>{sign}</h3><p>{text}</p></div>
    </li>)}</ul>
    <h2 id="veilig-betalen">{t.payTitle}</h2>
    <ul>{t.pay.map((line, index) => <li key={index}>{line}</li>)}</ul>
    <p>{t.more}</p>
    <h2 id="opgelicht">{t.scammedTitle}</h2>
    <ol>{t.scammed.map((line, index) => <li key={index}>{line}</li>)}</ol>
    <aside className="site-summary site-cta">
      <p>{t.cta}</p>
      <NextStep session={session} />
    </aside>
  </SitePage>;
}

/* ---------- Contact ---------- */

export function ContactPage({ session, mail = true, onSwitch }: PageProps) {
  const lang = useLang();
  const { site: s } = useT();
  const t = s.contact;
  const { F, Mail } = useParts();
  const [copied, setCopied] = useState(false);
  const timer = useRef(0);
  useEffect(() => () => window.clearTimeout(timer.current), []);
  async function copy() {
    try { await window.navigator.clipboard.writeText(factIn('email', lang) || s.placeholders.email); }
    catch { return; }
    setCopied(true);
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setCopied(false), 2000);
  }
  return <SitePage session={session} onSwitch={onSwitch} title={t.title} lead={<p className="site-lead">{t.lead}</p>}>
    <div className="site-address">
      <Mail />
      <button type="button" className="secondary" onClick={() => void copy()}>{copied ? t.copied : t.copy}</button>
      <span className="visually-hidden" role="status">{copied ? t.copiedStatus : ''}</span>
    </div>
    <h2>{t.whyTitle}</h2>
    <ul>{t.why.map(line => <li key={line}>{line}</li>)}</ul>
    <h2>{t.selfTitle}</h2>
    <ul>{t.self.filter(([, , to]) => mail || to !== routes.forgot).map(([before, link, to]) => <li key={to}>{before}<a {...linkTo(to)}>{link}</a></li>)}</ul>
    <h2>{t.whoTitle}</h2>
    <address className="site-who"><F k="name" /><br /><F k="address" />{site.kvkNone ? null : <><br />{s.kvk} <F k="kvk" /></>}</address>
    <p>{t.notMarktplaats}</p>
  </SitePage>;
}

/* ---------- 404 ---------- */

export function NotFoundPage({ session, onSwitch }: PageProps) {
  const t = useT().site.notFound;
  const parts = useParts();
  return <SitePage session={session} onSwitch={onSwitch} title={t.title} tabTitle={t.tabTitle} className="site-missing" lead={<p className="site-lead">{t.lead}</p>}>
    <p><NextStep session={session} home /></p>
    <p>{t.elsewhere(parts)}</p>
  </SitePage>;
}

// The page for a path in sitePages.
export function SitePageFor({ path, ...props }: PageProps & { path: string }): ReactNode {
  switch (path) {
    case routes.tips: return <TipsPage {...props} />;
    case routes.contact: return <ContactPage {...props} />;
    case routes.privacy: return <PrivacyPage {...props} />;
    case routes.terms: return <TermsPage {...props} />;
    case routes.agents: return <AgentsPage session={props.session} onSwitch={props.onSwitch} />;
    default: return <NotFoundPage {...props} />;
  }
}
