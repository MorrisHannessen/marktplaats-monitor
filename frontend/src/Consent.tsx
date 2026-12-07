import { useEffect, useRef, useState } from 'react';
import { APIError } from './api';
import { useLang, useT, type Lang } from './i18n';
import { PasswordLayout } from './Onboarding';
import { needsReauth, ReauthBlock, useReauth } from './Reauth';
import { go, linkTo, routes } from './router';
import type { API } from './types';

// /oauth/authorize (#33): an app such as Claude on claude.ai or ChatGPT asks
// for the account. The page shows the app's name and the host it sends the
// user back to: anyone can register an app called "Claude", but not one that
// returns to claude.ai. It always asks, also the second time. Signed out, the
// app shows sign-in first and comes back here (App.tsx).

interface Request { client_name: string; redirect_host: string; email: string }
// The server's answer: the request to show, or a mistake the app that asked
// may hear about, with the address back to it. That address is only followed
// with a click: anyone can register an app that returns to their own site.
interface Mistake { error_redirect: string; client_name: string; redirect_host: string }
type Answer = Request | Mistake;

// The question of an app, kept while its visitor signs in or up first. Only
// for this tab, for a quarter of an hour, and forgotten when the visitor goes
// elsewhere than signing in or up (App.tsx).
const authorizeKey = 'oauth-authorize';
export function rememberAuthorize() {
  try { window.sessionStorage.setItem(authorizeKey, JSON.stringify({ query: window.location.search, at: Date.now() })); } catch { /* no storage: sign-in still comes back by itself */ }
}
export function takeAuthorize(): string {
  try {
    const saved = window.sessionStorage.getItem(authorizeKey);
    window.sessionStorage.removeItem(authorizeKey);
    const value = saved ? JSON.parse(saved) as { query?: unknown; at?: unknown } : null;
    return value && typeof value.query === 'string' && value.query.startsWith('?') && typeof value.at === 'number' && Date.now() - value.at < 15 * 60_000 ? value.query : '';
  } catch { return ''; }
}
export function forgetAuthorize() {
  try { window.sessionStorage.removeItem(authorizeKey); } catch { /* nothing kept */ }
}

// Where the page goes after Toestaan or Weigeren. A function, so tests can watch it.
export let leaveTo = (url: string) => { window.location.assign(url); };
export function setLeaveTo(next: (url: string) => void) { leaveTo = next; }

export function ConsentPage({ api, accountLang }: { api: API; accountLang?: Lang }) {
  const lang = useLang();
  const { onboarding: { consent: t }, common, reauth: r } = useT();
  // Toestaan needs proof it's the owner (#107); Weigeren doesn't.
  const reauth = useReauth(api);
  const [aboutReauth, setAboutReauth] = useState(false);
  const query = window.location.search;
  // Here at last: the question needn't be kept any more.
  useEffect(() => { takeAuthorize(); }, []);
  const [request, setRequest] = useState<Request | null>(null);
  const [mistake, setMistake] = useState<Mistake | null>(null);
  const [error, setError] = useState('');
  const [busy, setBusy] = useState<'' | 'allow' | 'deny'>('');
  const [denied, setDenied] = useState(false);
  // Toestaan went through: the app opens; an app that isn't a web page leaves this tab here.
  const [allowed, setAllowed] = useState(false);
  const heading = useRef<HTMLHeadingElement>(null);
  // The page speaks the account's language.
  useEffect(() => { if (accountLang && accountLang !== lang) go(routes.authorize + query, true, accountLang); }, [accountLang, lang, query]);
  useEffect(() => {
    let current = true;
    api<Answer>(`/api/oauth/authorize${query}`).then(answer => {
      if (!current) return;
      if ('error_redirect' in answer) { setMistake(answer); return; }
      setRequest(answer);
    }).catch(failure => { if (current) setError(failure instanceof Error && failure.message ? failure.message : common.somethingWrong); });
    return () => { current = false; };
  }, [api, query, common.somethingWrong]);
  useEffect(() => { if (request || error || mistake) heading.current?.focus({ preventScroll: true }); }, [request, error, mistake]);
  async function decide(allow: boolean) {
    if (busy) return;
    setBusy(allow ? 'allow' : 'deny'); setError(''); setAboutReauth(false);
    try {
      if (allow) await reauth.prove(reauth.state?.password ? r.missingPassword : r.missingCode);
      const answer = await api<{ redirect: string }>('/api/oauth/authorize', 'POST', { query, allow });
      if (allow) setAllowed(true); else setDenied(true);
      setBusy('');
      leaveTo(answer.redirect);
    } catch (failure) {
      if (needsReauth(failure)) reauth.stale();
      setAboutReauth(failure instanceof APIError && failure.body.field === 'reauth');
      setError(failure instanceof Error && failure.message ? failure.message : common.somethingWrong);
      setBusy('');
    }
  }
  const back = <a className="ob-pill-link" {...linkTo(routes.home)}><span aria-hidden="true">←</span> {t.toDashboard}</a>;
  if (mistake) return <PasswordLayout back={back} panel={t.panel}>
    <div className="ob-intro">
      <h1 ref={heading} tabIndex={-1}>{t.failedTitle}</h1>
      <p>{t.mistake(mistake.client_name)}</p>
    </div>
    <button type="button" className="ob-deny" onClick={() => leaveTo(mistake.error_redirect)}>{t.backTo(mistake.redirect_host)}</button>
  </PasswordLayout>;
  if (!request) return <PasswordLayout back={back} panel={t.panel}>
    {error ? <div className="ob-intro">
      <h1 ref={heading} tabIndex={-1}>{t.failedTitle}</h1>
      <p role="alert">{error}</p>
    </div> : <p className="ob-key-note" role="status">{t.loading}</p>}
  </PasswordLayout>;
  const name = request.client_name;
  return <PasswordLayout back={back} panel={t.panel}>
    <div className="ob-intro">
      <h1 ref={heading} tabIndex={-1}>{t.title(name)}</h1>
      <p>{t.asks(name)}</p>
      {/* The host apart from the name the app chose, isolated so no text in
          the name can turn it around (#112). */}
      <p className="ob-host">{request.redirect_host.includes('://') ? t.returnsToApp : t.returnsTo} <strong data-testid="consent-host"><bdi>{request.redirect_host}</bdi></strong></p>
    </div>
    <div className="ob-consent">
      <p>{t.can(name)}</p>
      <ul>{t.list.map(line => <li key={line}>{line}</li>)}</ul>
      <p className="ob-consent-not">{t.cannot(name)}</p>
    </div>
    <ReauthBlock api={api} reauth={reauth} level={2} inputId="consent-reauth" invalid={aboutReauth} errorId="consent-error" disabled={!!busy || denied || allowed} />
    {error && <p id="consent-error" role="alert" className="ob-error">{error}</p>}
    <div className="ob-consent-actions" aria-busy={!!busy}>
      <button type="button" className={'ob-go' + (busy === 'allow' ? ' is-busy' : '')} disabled={!!busy || denied || allowed} onClick={() => void decide(true)}>{busy === 'allow' ? t.allowing : t.allow}</button>
      <button type="button" className="ob-deny" disabled={!!busy || denied || allowed} onClick={() => void decide(false)}>{t.deny}</button>
    </div>
    <div role="status">{denied && <p className="ob-note">{t.denied(name)}</p>}{allowed && <p className="ob-note is-ok">{t.allowed(request.redirect_host)}</p>}</div>
    <p className="ob-switch">{t.signedInAs(request.email)}<br />{t.revoke}</p>
  </PasswordLayout>;
}
