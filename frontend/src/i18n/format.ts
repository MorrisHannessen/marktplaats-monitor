import type { BadgeState, Config, RuntimeView } from '../types';
import { localeOf, useLang, type Lang } from './index';

// Dates, amounts, intervals and states in one language. Components use
// useFormat(); code outside React calls formatters(lang). Replaces the Dutch
// helpers of nl.ts and the English ones of format.ts.
const words = {
  nl: {
    notYet: 'nog niet', justNow: 'zojuist', minAgo: (n: number) => `${n} min geleden`, hoursAgo: (n: number) => `${n} uur geleden`,
    daysAgo: (n: number) => `${n} ${n === 1 ? 'dag' : 'dagen'} geleden`,
    hours: (n: number) => `${n} uur`, minutes: (n: number) => `${n} min`, seconds: (n: number) => `${n} sec`,
    max: (amount: string) => `Max ${amount}`, from: (amount: string) => `Vanaf ${amount}`, noMax: 'Geen maximumprijs',
    wholeCountry: 'heel Nederland',
    paused: 'Gepauzeerd', blocked: 'Gestopt door een toegangsfout', busy: 'Nu bezig…', around: (time: string) => `Rond ${time}`, queued: 'In de wachtrij',
    states: { queued: 'Actief', waiting: 'Actief', checking: 'Bezig', paused: 'Gepauzeerd', stopped: 'Gestopt', new: 'Nieuw', unavailable: 'Niet beschikbaar' } satisfies Record<BadgeState, string>,
  },
  en: {
    notYet: 'not yet', justNow: 'just now', minAgo: (n: number) => `${n} min ago`, hoursAgo: (n: number) => `${n} ${n === 1 ? 'hour' : 'hours'} ago`,
    daysAgo: (n: number) => `${n} ${n === 1 ? 'day' : 'days'} ago`,
    hours: (n: number) => `${n} ${n === 1 ? 'hour' : 'hours'}`, minutes: (n: number) => `${n} min`, seconds: (n: number) => `${n} sec`,
    max: (amount: string) => `Up to ${amount}`, from: (amount: string) => `From ${amount}`, noMax: 'No max price',
    wholeCountry: 'all of the Netherlands',
    paused: 'Paused', blocked: 'Stopped by an access error', busy: 'Checking now…', around: (time: string) => `Around ${time}`, queued: 'In the queue',
    states: { queued: 'Active', waiting: 'Active', checking: 'Checking', paused: 'Paused', stopped: 'Stopped', new: 'New', unavailable: 'Unavailable' } satisfies Record<BadgeState, string>,
  },
} satisfies Record<Lang, unknown>;

export function formatters(lang: Lang) {
  const w = words[lang];
  const locale = localeOf(lang);
  // An amount in cents: "€ 125,50" or "€125.50"; whole euros without decimals.
  const euro = (cents: number) => new Intl.NumberFormat(locale, { style: 'currency', currency: 'EUR', maximumFractionDigits: cents % 100 ? 2 : 0 }).format(cents / 100);
  // A moment: "3 nov, 21:40"; with seconds for the settings editor.
  const time = (ms?: number, withSeconds = false) => ms ? new Date(ms).toLocaleString(locale, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', ...(withSeconds ? { second: '2-digit' } : {}) }) : w.notYet;
  function ago(ms: number, now = Date.now()) {
    const minutes = Math.max(0, Math.round((now - ms) / 60000));
    if (minutes < 1) return w.justNow;
    if (minutes < 60) return w.minAgo(minutes);
    const hours = Math.round(minutes / 60);
    return hours < 24 ? w.hoursAgo(hours) : w.daysAgo(Math.round(hours / 24));
  }
  // How often: "elke 5 min".
  // An interval without "every": "5 min", "2 uur".
  const interval = (seconds: number) => seconds % 3600 === 0 ? w.hours(seconds / 3600) : seconds % 60 === 0 ? w.minutes(seconds / 60) : w.seconds(seconds);
  function priceRule(config: Config) {
    const { min_price_eur: min, max_price_eur: max } = config.notifications;
    if (min !== null && max !== null) return `${euro(min * 100)} – ${euro(max * 100)}`;
    if (max !== null) return w.max(euro(max * 100));
    if (min !== null) return w.from(euro(min * 100));
    return w.noMax;
  }
  function area(config: Config) {
    const { postcode, distance_meters: meters } = config.search;
    if (!postcode) return w.wholeCountry;
    return meters ? `${postcode} + ${meters / 1000} km` : postcode;
  }
  function nextCheck(status?: RuntimeView | null) {
    if (!status || status.state === 'paused') return w.paused;
    if (status.state === 'stopped') return w.blocked;
    if (status.state === 'checking') return w.busy;
    // The state is as old as the last refresh; the clock catches a check that came due since.
    return status.state === 'waiting' && status.next_poll_ms > Date.now() ? w.around(time(status.next_poll_ms)) : w.queued;
  }
  // A watch state from the server, or one of the settings page's own two, in lang.
  const state = (name: BadgeState) => w.states[name];
  return { lang, locale, euro, time, ago, interval, priceRule, area, nextCheck, state };
}

export type Format = ReturnType<typeof formatters>;
const cache = { nl: formatters('nl'), en: formatters('en') };
export const useFormat = (): Format => cache[useLang()];
