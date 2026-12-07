import { langs, useLang, useT, type Lang } from './i18n';
import { go, pageOf, pathIn, useLocation } from './router';

// The browser remembers the language a visitor picked, for a year. The server
// reads it to send a Dutch address to its English page (internal/web/pages.go).
export function rememberLang(lang: Lang) {
  try { document.cookie = `lang=${lang}; Path=/; Max-Age=31536000; SameSite=Lax`; } catch { /* cookies blocked: the URL still decides */ }
}

// Opens the page that is open now in lang, keeping its query.
export function openIn(lang: Lang, replace = false) {
  rememberLang(lang);
  go(pageOf(window.location.pathname).path + window.location.search, replace, lang);
}

// NL · EN: the current language in bold, the other one a real link to the same
// page in that language. Signed in, onSwitch saves the choice on the account
// before the page changes. names shows "Nederlands · English" instead.
export function LanguageSwitch({ onSwitch, names = false, className = 'language-switch' }: { onSwitch?: (lang: Lang) => Promise<void> | void; names?: boolean; className?: string }) {
  const lang = useLang();
  const t = useT().common.language;
  const location = useLocation();
  const query = location.params.toString();
  return <nav className={className} aria-label={t.label}>{langs.map((option, index) => {
    const label = names ? t.names[option] : t.short[option];
    const separator = index > 0 ? <span aria-hidden="true"> · </span> : null;
    if (option === lang) return <span key={option}>{separator}<strong lang={option} aria-current="true">{label}</strong></span>;
    return <span key={option}>{separator}<a lang={option} hrefLang={option} title={t.switchTo[option]} href={pathIn(location.path, option) + (query ? `?${query}` : '')}
      onAuxClick={() => rememberLang(option)}
      onClick={async event => {
        rememberLang(option);
        if (event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
        event.preventDefault();
        try { await onSwitch?.(option); } finally { openIn(option); }
      }}>{label}</a></span>;
  })}</nav>;
}
