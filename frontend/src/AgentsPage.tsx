import { useEffect, useRef, useState, type ReactNode } from 'react';
import { useLang, useT, type Lang } from './i18n';
import { Lookout } from './Lookout';
import { linkTo, navigatedInApp, routes, scrollToHash } from './router';
import { SiteFooter, SiteHeader, useTitle } from './Site';
import type { Session } from './types';

// /ai-agents (#33): using the app through an AI agent, for people and for the
// agents themselves. The server puts the same text into the HTML for agents
// that don't run JavaScript (internal/web/agents_page.go); this replaces it.

type Props = { session: Session | null; onSwitch?: (lang: Lang) => Promise<void> | void };

// i18n-ignore-start: app names
const agentNames = ['Claude', 'ChatGPT', 'Claude Code', 'Codex', 'Cursor', 'VS Code'];
// i18n-ignore-end
type Tab = 'claude' | 'chatgpt' | 'code' | 'other';
// i18n-ignore: app names on the tabs
const tabNames: Record<Tab, string> = { claude: 'Claude', chatgpt: 'ChatGPT', code: 'Claude Code', other: '…' };

function useCopy() {
  const [copied, setCopied] = useState('');
  const timer = useRef(0);
  useEffect(() => () => window.clearTimeout(timer.current), []);
  async function copy(id: string, text: string) {
    try { await window.navigator.clipboard.writeText(text); } catch { return; }
    setCopied(id);
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setCopied(''), 2000);
  }
  return { copied, copy };
}

// Line drawings in the style of the homepage, one per card.
const icons: ReactNode[] = [
  <><circle cx="22" cy="20" r="11" /><path d="m30 28 9 9" /><path className="agents-accent" d="M45 8l2 4 4 1-4 1-2 4-1-4-4-1 4-1z" /></>,
  <><path d="M6 34h44M14 34V18M28 34V10M42 34V24" /><path className="agents-accent" d="M8 26l10-6 10 4 16-12" /></>,
  <><path d="M20 8h18l8 8v20H20zM38 8v8h8M27 24h12M27 30h8" /><path className="agents-accent" d="M8 22h8M8 28h8" /></>,
  <><circle cx="28" cy="22" r="13" /><path className="agents-accent" d="M28 15v7l5 3" /></>,
  <><path d="M18 30V20a10 10 0 0 1 20 0v10l4 4H14zM24 38a4 4 0 0 0 8 0" /><path className="agents-accent" d="M44 10c2 2 3 4 3 7M12 10c-2 2-3 4-3 7" /></>,
  <><circle cx="22" cy="17" r="7" /><path d="M10 37c1-7 6-11 12-11s11 4 12 11" /><path className="agents-accent" d="m36 20 4 4 8-9" /></>,
];
const safeIcons: ReactNode[] = [
  <><rect x="8" y="14" width="24" height="17" rx="3" /><path d="M13 14V9a7 7 0 0 1 14 0v5" /><path className="agents-accent" d="M4 4l32 28" /></>,
  <><circle cx="12" cy="17" r="6" /><path d="M18 17h18M30 17v6M35 17v4" /></>,
  <><path d="M6 6h28v18H18l-7 6v-6H6z" /><path className="agents-accent" d="M20 11v6M20 20.5v.01" /></>,
  <><path d="M6 28h28M10 28V18M18 28V12M26 28V16M34 28V8" /><path className="agents-accent" d="M4 8h32" strokeDasharray="3 3" /></>,
];
const Icon = ({ children, small = false }: { children: ReactNode; small?: boolean }) =>
  <svg className="agents-icon" viewBox={small ? '0 0 40 34' : '0 0 56 44'} fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">{children}</svg>;

// The example chat plays line by line, then starts again; without motion it
// shows every line at once.
const chatLines = 9;
const still = () => !!window.matchMedia?.('(prefers-reduced-motion: reduce)').matches;
function useChat() {
  const [shown, setShown] = useState(() => still() ? chatLines : 0);
  useEffect(() => {
    if (still()) return;
    let step = 0;
    const timer = window.setInterval(() => {
      step = (step + 1) % (chatLines + 4);
      setShown(Math.min(step, chatLines));
    }, 1300);
    return () => window.clearInterval(timer);
  }, []);
  return shown;
}

function Prompt({ id, text, label, copy, copied, t }: { id: string; text: string; label: string; copy: (id: string, text: string) => void; copied: string; t: { copy: string; copied: string } }) {
  return <div className="agents-prompt">
    <p><small>{label}</small>{text}</p>
    <button type="button" className="agents-copy" onClick={() => void copy(id, text)}>{copied === id ? t.copied : t.copy}</button>
  </div>;
}

export function AgentsPage({ session, onSwitch }: Props) {
  const lang = useLang();
  const { agents: t } = useT();
  useTitle(t.tabTitle);
  const { copied, copy } = useCopy();
  const [tab, setTab] = useState<Tab>('claude');
  const shown = useChat();
  const mcp = `${window.location.origin}/mcp`;
  const command = tab === 'code' ? `claude mcp add --transport http marktplaats-monitor ${mcp}` : mcp; // i18n-ignore: a command
  const heading = useRef<HTMLHeadingElement>(null);
  // Arriving from another page without a reload, focus starts at the heading,
  // as on the other site pages; a #section in the address scrolls there.
  useEffect(() => { if (!scrollToHash() && navigatedInApp()) heading.current?.focus({ preventScroll: true }); }, []);
  const tabs = Object.keys(tabNames) as Tab[];
  // The tabs: arrow keys, Home and End move between them; only the chosen one is a Tab stop.
  function onTabKey(event: { key: string; preventDefault(): void }) {
    const at = tabs.indexOf(tab);
    const next = { ArrowRight: at + 1, ArrowLeft: at - 1, Home: 0, End: tabs.length - 1 }[event.key];
    if (next === undefined) return;
    event.preventDefault();
    const to = tabs[(next + tabs.length) % tabs.length];
    setTab(to);
    document.getElementById(`agents-tab-${to}`)?.focus();
  }
  const line = (i: number) => i < shown ? '' : ' is-hidden';
  const f = t.forAgents;
  return <div className="landing agents" lang={lang}>
    <SiteHeader session={session} onSwitch={onSwitch} />
    <main className="landing-main" aria-busy={session === null}>
      <section className="agents-hero">
        <div>
          <h1 ref={heading} tabIndex={-1} className="agents-title">{t.title[0]} <span>{t.title[1]}</span></h1>
          <p className="agents-lead">{t.lead}</p>
          <Prompt id="hero" text={t.prompt} label={t.promptLabel} copy={copy} copied={copied} t={t} />
          <p className="agents-works">{t.worksWith} {agentNames.map(name => <span key={name} className="agents-chip">{name}</span>)}</p>
        </div>
        <figure className="agents-chat" aria-label={t.chat.label}>
          <div className="agents-chat-top" aria-hidden="true"><span className="agents-chat-dot" />{t.chat.title}<small>{t.chat.example}</small></div>
          <div className="agents-feed" aria-hidden="true">
            <p className={'agents-msg is-user' + line(0)}>{t.chat.user}</p>
            {/* i18n-ignore: the app's name, as a chat app shows it */}
            <p className={'agents-msg is-tool' + line(1)}><Lookout /><b>Marktplaats Monitor</b> {t.chat.linked}</p>
            <div className={'agents-msg is-ask' + line(2)}>{t.chat.terms}<span className="agents-choice"><b>{t.chat.yes}</b><span>{t.chat.no}</span></span></div>
            <p className={'agents-msg is-tool' + line(3)}><span className="agents-tick">✓</span>{t.chat.code}</p>
            <p className={'agents-msg is-tool' + line(4)}><span className="agents-tick">✓</span>{t.chat.made}</p>
            <p className={'agents-msg is-bot' + line(5)}>{t.chat.done}</p>
            <p className={'agents-msg is-later' + line(6)}>{t.chat.later}</p>
            {/* i18n-ignore: an amount */}
            <div className={'agents-msg is-deal' + line(7)}><div><b>{t.chat.deal}</b><small>{t.chat.where}</small><span className="agents-risk">{t.chat.risk}</span></div><strong>€255</strong></div>
            <p className={'agents-msg is-bot' + line(8)}>{t.chat.ask}</p>
          </div>
          <p className="agents-chat-input" aria-hidden="true">{t.chat.input}</p>
        </figure>
      </section>

      <section className="agents-section agents-connect" aria-labelledby="agents-connect-title">
        <div>
          <h2 id="agents-connect-title" className="offset-title">{t.connectTitle[0]} <span>{t.connectTitle[1]}</span></h2>
          <p className="how-lead">{t.connectLead}</p>
        </div>
        <div>
          <div className="agents-tabs" role="tablist" aria-label={t.tabsLabel} onKeyDown={onTabKey}>
            {tabs.map(id => <button key={id} id={`agents-tab-${id}`} type="button" role="tab" aria-selected={tab === id} aria-controls="agents-tab-panel" tabIndex={tab === id ? 0 : -1} onClick={() => setTab(id)}>{id === 'other' ? t.where.other : tabNames[id]}</button>)}
          </div>
          <div className="agents-term" id="agents-tab-panel" role="tabpanel" aria-labelledby={`agents-tab-${tab}`}>
            <div className="agents-term-top"><span>{t.where[tab]}</span>
              {tab !== 'other' && <button type="button" className="agents-copy is-small" onClick={() => void copy('tab', command)}>{copied === 'tab' ? t.copied : t.copy}</button>}</div>
            {tab !== 'other' ? <pre>{command}</pre> : null}
            <p>{t.steps[tab]}{tab === 'other' && <> <a {...linkTo(routes.connect)}>{t.toConnect} →</a></>}</p>
          </div>
          <ol className="agents-after">{t.after.map(([title, text]) => <li key={title}><b>{title}</b>{text}</li>)}</ol>
        </div>
      </section>

      <section className="agents-section" aria-labelledby="agents-can-title">
        <h2 id="agents-can-title" className="offset-title">{t.canTitle[0]} <span>{t.canTitle[1]}</span></h2>
        <p className="how-lead">{t.canLead}</p>
        <ul className="agents-cards">{t.can.map(([title, text, quote], i) => <li key={title} className="agents-card">
          <Icon>{icons[i]}</Icon><h3>{title}</h3><p>{text}</p><q>{quote}</q>
        </li>)}</ul>
      </section>

      <section className="agents-section" aria-labelledby="agents-alerts-title">
        <h2 id="agents-alerts-title" className="offset-title">{t.alertsTitle[0]} <span>{t.alertsTitle[1]}</span></h2>
        <p className="how-lead">{t.alertsLead}</p>
        <ul className="agents-cards is-three">{t.alerts.map(([tag, title, text], i) => <li key={title} className="agents-card agents-way">
          {tag && <span className="agents-tag">{tag}</span>}
          <h3>{title}</h3><p>{text}</p>
          {i === 0 && <p className="agents-mini is-telegram"><b>{t.miniTelegram[0]}</b><br />{t.miniTelegram[1]}<br />{t.miniTelegram[2]}</p>}
          {i === 1 && <p className="agents-mini is-mail"><b>{t.miniMail[0]}</b><br /><span>{t.miniMail[1]}</span></p>}
          {i === 2 && <p className="agents-mini is-morning"><small>{t.miniMorning[0]}</small>{t.miniMorning[1]}</p>}
        </li>)}</ul>
      </section>

      <section className="agents-section" aria-labelledby="agents-safe-title">
        <h2 id="agents-safe-title" className="offset-title">{t.safeTitle}</h2>
        <ul className="agents-safe">{t.safe.map(([title, text], i) => <li key={title}><Icon small>{safeIcons[i]}</Icon><h3>{title}</h3><p>{text}</p></li>)}</ul>
      </section>

      <section className="agents-section agents-for" id="voor-agents" aria-labelledby="agents-for-title">
        <div>
          <h2 id="agents-for-title" className="offset-title">{t.agentsTitle[0]} <span>{t.agentsTitle[1]}</span></h2>
          <p className="how-lead">{t.agentsLead}</p>
          {/* /mcp answers a browser with 401: it is shown, not linked. */}
          <ul className="agents-links">{t.agentsLinks.map(([label, href]) => <li key={href}>{href === '/mcp' ? <span>{label} <code>{mcp}</code></span> : <a href={href}>{label} <code>{href}</code></a>}</li>)}</ul>
        </div>
        <div className="agents-doc" lang="en">
          <h3>{f.title}</h3>
          <p className="agents-doc-soft">{f.about}</p>
          <h4>{f.connectTitle}</h4>
          {f.connect.map(text => <p key={text}>{text.replace('{url}', mcp)}</p>)}
          <h4>{f.signTitle}</h4>
          <ol>{f.sign.map(text => <li key={text}>{text}</li>)}</ol>
          <h4>{f.rulesTitle}</h4>
          <ul>{f.rules.map(text => <li key={text}>{text}</li>)}</ul>
        </div>
      </section>

      <section className="agents-section closing agents-closing" aria-labelledby="agents-closing-title">
        <div className="closing-inner">
          <h2 id="agents-closing-title">{t.closing}</h2>
          <Prompt id="closing" text={t.prompt} label={t.promptLabel} copy={copy} copied={copied} t={t} />
          <p className="agents-self">{t.orSelf}<a {...linkTo(routes.start)}>{t.startFree}</a>{t.onSite}</p>
        </div>
      </section>
    </main>
    <SiteFooter session={session} onSwitch={onSwitch} />
  </div>;
}
