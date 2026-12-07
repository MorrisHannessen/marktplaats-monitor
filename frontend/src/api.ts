import type { API } from './types';
import { messages } from './i18n';
import { currentLang } from './router';

export class APIError extends Error {
  // body is the whole answer, for an error that carries more than its text,
  // such as the 409 for a deleted account (#17).
  constructor(message: string, readonly status: number, readonly body: Record<string, unknown> = {}) { super(message); }
}
// The server's 503 for a step that needs email while email is off: a code, a
// link or a reset. Its message comes in the page's language, ready to show.
export const mailOff = (failure: unknown): failure is APIError => failure instanceof APIError && failure.body.code === 'mail.off';
// Fired when the server no longer accepts the session cookie, so the app can show sign-in.
export const unauthorizedEvent = 'app:unauthorized';
type PriceCheckJob<T> = { id: string; status: 'pending' | 'running' | 'done' | 'failed'; result?: T; error?: string };

const wait = (ms: number) => new Promise<void>(resolve => setTimeout(resolve, ms));

// A price check runs on a scraper: start it, then ask for it until it is done.
// The server gives up on a check after three minutes, so this ends too.
// After the price, the scraper reads the bids of the bid listings
// (bids_waiting): with later, the check is asked for again until it has them,
// and later gets each version; it returns false to stop asking.
export async function runPriceCheck<T>(api: API, query: string, later?: (result: T) => boolean): Promise<T> {
  // Only a page that shows bids asks for them: each costs a listing page.
  let job = await api<PriceCheckJob<T>>('/api/price-check', 'POST', later ? { query, bids: true } : { query });
  for (let polls = 0; job.status === 'pending' || job.status === 'running'; polls++) {
    await wait(polls === 0 ? 250 : 1500);
    job = await api<PriceCheckJob<T>>(`/api/price-check/${encodeURIComponent(job.id)}`);
  }
  if (job.status !== 'done' || !job.result) throw new APIError(job.error || messages[currentLang()].common.somethingWrong, 502);
  if (later && bidsWaiting(job.result)) void followBids(api, job.id, later, job.result);
  return job.result;
}

const bidsWaiting = (result: unknown) => !!(result as { bids_waiting?: boolean } | null)?.bids_waiting;

// The scraper reads at most 25 listing pages, a few seconds apart; three
// minutes is plenty. Giving up, later gets the last version without the wait:
// the bids it didn't get say they weren't checked.
async function followBids<T>(api: API, id: string, later: (result: T) => boolean, first: T) {
  let last = first;
  for (let polls = 0; polls < 90; polls++) {
    await wait(2000);
    let job: PriceCheckJob<T>;
    try { job = await api<PriceCheckJob<T>>(`/api/price-check/${encodeURIComponent(id)}`); }
    catch { break; }
    if (job.status !== 'done' || !job.result) break;
    last = job.result;
    if (!later(last) || !bidsWaiting(last)) return;
  }
  later(stopWaiting(last));
}

type Waiting = { bids_waiting?: boolean; groups?: { items?: { bid_state?: string }[]; unpriced?: { bid_state?: string }[] }[] };
function stopWaiting<T>(result: T): T {
  const check = result as Waiting;
  const unread = <I extends { bid_state?: string }>(items: I[] = []) => items.map(item => item.bid_state === 'waiting' ? { ...item, bid_state: 'unread' } : item);
  return { ...check, bids_waiting: false, groups: check.groups?.map(g => ({ ...g, items: unread(g.items), unpriced: unread(g.unpriced) })) } as T;
}

export function createAPI(): API {
  let csrf = '';
  return async <T,>(path: string, method = 'GET', body?: unknown): Promise<T> => {
    const response = await fetch(path, {
      method,
      // The server answers, errors included, in the language of the page.
      headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf, 'Accept-Language': currentLang() },
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: AbortSignal.timeout(35000),
    });
    const token = response.headers.get('X-CSRF-Token');
    if (token) csrf = token;
    const result = await response.json().catch(() => ({}));
    if (response.status === 401 && path !== '/api/login') window.dispatchEvent(new Event(unauthorizedEvent));
    if (!response.ok) throw new APIError(result.error || messages[currentLang()].common.somethingWrong, response.status, result);
    return result as T;
  };
}
