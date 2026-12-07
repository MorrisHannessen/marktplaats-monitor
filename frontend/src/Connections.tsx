import { useT } from './i18n';

// The shared connections (admins only) live under Profiel: one row each in its
// Koppelingen group, and each row opens that connection on its own page.
export type Connection = 'telegram' | 'ai' | 'marktplaats';
export const connections: readonly Connection[] = ['telegram', 'ai', 'marktplaats'];
export interface ConnectionBadge { text: string; tone?: 'running' | 'blocked' }

export function ConnectionRows({ badges, working, open }: {
  badges: Record<Connection, ConnectionBadge>; working: boolean;
  open: (connection: Connection, trigger: HTMLButtonElement) => void;
}) {
  const { app: t } = useT();
  return <ul className="connection-rows">{connections.map(id => <li key={id}>
    <button type="button" className="connection-row" data-connection={id} disabled={working} onClick={event => open(id, event.currentTarget)}>
      {/* The space keeps the name and the badge apart for a screen reader; the row is flex, so it takes no room. */}
      <span className="connection-name">{t[id].title}</span>{' '}
      {badges[id].text && <span className={'badge' + (badges[id].tone ? ' ' + badges[id].tone : '')}>{badges[id].text}</span>}
      <span className="connection-go" aria-hidden="true">›</span>
    </button>
  </li>)}</ul>;
}
