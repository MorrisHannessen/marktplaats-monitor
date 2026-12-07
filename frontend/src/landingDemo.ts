import { messages, type Lang } from './i18n';
import { currentLang } from './router';
import type { API, Config, DashboardView, Deal, DealsView, RuntimeView, ScamCheck, Watch } from './types';

// Invented listings for the public homepage. The UI pictures render the real
// app components against this data, so they always match the product.

// Things people hunt for on Marktplaats (the ideas of the landing texts). The
// homepage shows four at random under the search box, as product names only.
// searchIdeas is the Dutch list; searchIdeasFor(lang) the list of a language.
export const searchIdeas = messages.nl.landing.ideas;
export const searchIdeasFor = (lang: Lang) => messages[lang].landing.ideas;

function config(query: string, max: number): Config {
  return {
    messaging: { mode: 'off', template: '', max_age_minutes: 60 },
    search: { discovery: 'deals', query, include_reserved: true, parent_category_id: null, category_id: null, postcode: '', distance_meters: null, min_price_eur: null, max_price_eur: null,
      sort_by: 'SORT_INDEX', sort_order: 'DECREASING', limit: 50, offset: 0, attribute_ids: [], attribute_keys: [], attribute_ranges: [], offered_since: '', extra_params: {} },
    monitor: { enabled: true, interval_seconds: 300, notify_existing_on_first_run: false, seller_checks: true },
    notifications: { enabled: false, min_price_eur: null, max_price_eur: max, allowed_price_types: ['FIXED'], include_keywords: [], exclude_keywords: [], exclude_reserved: true,
      exclude_promoted: false, notify_on_price_drop: false, min_price_drop_eur: 5, max_alert_age_minutes: 60 },
  };
}
const minutes = (n: number) => Date.now() - n * 60000;
const noTelegram: Watch['telegram'] = { ready: false, token_configured: false, token_state: 'none', bot: '', linked_chats: 0, blocked_chats: 0 };
function watch(id: string, query: string, max: number): Watch {
  const status: RuntimeView = { state: 'waiting', monitor_enabled: true, notifications_enabled: false, busy: false, revision: 1, products: 214, sent_alerts: 0, pending_alerts: 0,
    next_poll_ms: Date.now() + 3 * 60000, last_success_ms: minutes(2), blocked_reason: '', last_error: '', last_action_error: '', last_result: null };
  return { id, config: config(query, max), revision: 1, telegram: noTelegram, status };
}
const seller = (name: string, years: number | null, reviews: number | null, verified: string[]): ScamCheck['seller'] =>
  ({ name, checked: true, business: false, active_years: years, reviews, rating: reviews ? 4.8 : 0, verified });
// i18n-ignore-start: demo data in the form the server sends it (listing titles are the seller's own words)
function deal(id: string, title: string, city: string, cents: number, median: number, extra: Partial<Deal>, scam: ScamCheck): Deal {
  return {
    product: { id, title, description: '', url: '', price_cents: cents, price_type: 'FIXED', city, reserved: false, promoted: false },
    facts: { family: '', model: 'Mac mini M4', edition: 'Not specified', storage: '16GB · 256GB', extras: [], warnings: [], eligible: true },
    first_seen_ms: minutes(40), last_seen_ms: minutes(3), best_price_cents: cents, saved_at_ms: minutes(38), saved_reason: 'At or below your alert price when saved',
    at_target: cents <= 40000, good_deal: cents <= median * 0.85, stale: false, comparable_count: 23, median_cents: median,
    below_median_percent: Math.round((1 - cents / median) * 100), scam, ...extra,
  };
}
// The listing titles are a seller's own words, so they stay Dutch, as on Marktplaats.
// model is the one the AI check uses now (GET /api/session), so the example says it.
export function macDeals(lang: Lang = 'nl', model = 'gpt-6-luna'): Deal[] {
  const t = messages[lang].landing.demo;
  return [
    deal('demo-1', 'Apple Mac mini M4 16GB 256GB, nieuw in doos', 'Aardenburg', 32500, 52000, { at_target: false, good_deal: false, saved_at_ms: 0, saved_reason: '' }, {
      level: 'likely', score: 9, percent: 94, source: 'ai', reasons: t.scamReasons,
      ai: { percent: 94, verdict: 'likely_scam', summary: t.scamSummary, reasons: t.scamAIReasons,
        ai_written_description: true, odd_details: t.scamOdd, model, checked_ms: minutes(3) },
      photo_matches: [], seller: seller('M. de Vries', 0, 0, []),
    }),
    deal('demo-2', 'Mac mini M4 16GB 256GB, 3 maanden oud, bon aanwezig', 'Utrecht', 34900, 52000, {}, {
      level: 'none', score: 0, percent: 6, source: 'ai', reasons: [],
      ai: { percent: 6, verdict: 'looks_normal', summary: t.trustedSummary, reasons: [], ai_written_description: false, odd_details: [], model, checked_ms: minutes(9) },
      photo_matches: [], seller: seller('Jan', 9, 41, ['bank', 'phone']),
    }),
    deal('demo-3', 'Apple Mac mini M4 (2024) zilver', 'Amersfoort', 39500, 52000, {}, {
      level: 'none', score: 1, percent: 12, source: 'ai', reasons: [],
      ai: { percent: 12, verdict: 'looks_normal', summary: t.plainSummary, reasons: [], ai_written_description: false, odd_details: [], model, checked_ms: minutes(21) },
      photo_matches: [], seller: seller('Sanne', 4, 12, ['bank']),
    }),
  ];
}
// The listings the homepage's scam card goes round: a scam, a normal one, a
// doubtful one, and one only the rules have seen so far. model as in macDeals.
export function scamRound(lang: Lang = 'nl', model = 'gpt-6-luna'): Deal[] {
  const t = messages[lang].landing.demo;
  const [scam, normal] = macDeals(lang, model);
  return [
    { ...scam, scam: { ...scam.scam!, rules: ['shipping_only', 'new_account', 'far_corner'] } },
    normal,
    deal('demo-r3', 'Mac mini M4 16GB, zo goed als nieuw', 'Vaals', 37500, 52000, {}, {
      level: 'possible', score: 25, percent: 48, source: 'ai', reasons: t.doubtReasons, rules: ['far_corner', 'new_account'],
      ai: { percent: 48, verdict: 'suspicious', summary: t.doubtSummary, reasons: t.doubtAIReasons, ai_written_description: false, odd_details: t.doubtOdd, model, checked_ms: minutes(21) },
      photo_matches: [], seller: seller('Sem', 0, 1, ['phone']),
    }),
    deal('demo-r4', 'Mac mini M4 256GB nieuw', 'Delfzijl', 29900, 52000, {}, {
      level: 'possible', score: 35, percent: 35, source: 'rules', reasons: t.rulesReasons, rules: ['shipping_only', 'far_corner', 'new_account_ship'], ai: null,
      photo_matches: [], seller: { name: 'Kim', checked: false, business: false, active_years: null, reviews: null, rating: 0, verified: [] },
    }),
  ];
}
function view(items: Deal[]): DealsView {
  return { items, total: items.length, saved: items.length, review: 0, offset: 0, has_more: false, truncated: false, assessed_ms: Date.now(), at_target: items.filter(d => d.at_target).length };
}
export function demoDashboard(): DashboardView {
  return { watches: [watch('mac', 'Mac mini M4', 400), watch('ps5', 'PS5 Slim', 300)], defaults: config('', 0), telegram: noTelegram,
    shared: { next_request_ms: 0, blocked_reason: '', last_error: '', gap_seconds: 60 }, limit: null };
}
export const demoAPI: API = async <T,>(path: string) => {
  const ps5 = [deal('demo-p1', 'PS5 Slim Disc + 2 controllers', 'Utrecht', 24000, 33500, { facts: { family: 'ps5', model: 'PS5 Slim', edition: 'Disc', storage: '1TB', extras: ['2 controllers mentioned'], warnings: [], eligible: true } },
    { level: 'none', score: 0, percent: 4, source: 'ai', reasons: [], ai: null, photo_matches: [], seller: seller('Kees', 6, 18, ['bank', 'phone']) })];
  return (path.startsWith('/api/watches/ps5') ? view(ps5) : view(macDeals(currentLang()))) as T;
};
// i18n-ignore-end
