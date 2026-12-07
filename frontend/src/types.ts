import type { Lang } from './i18n';
export interface Config {
  messaging?: { mode: 'off' | 'drafts'; template: string; max_age_minutes: number };
  search: {
    discovery?: 'deals' | 'manual' | '';
    query: string;
    include_reserved: boolean;
    parent_category_id: number | null;
    category_id: number | null;
    postcode: string;
    distance_meters: number | null;
    min_price_eur: number | null;
    max_price_eur: number | null;
    sort_by: string;
    sort_order: string;
    limit: number;
    offset: number;
    attribute_ids: number[] | null;
    attribute_keys: string[] | null;
    attribute_ranges: string[] | null;
    offered_since: string;
    extra_params: Record<string, string[]> | null;
  };
  monitor: { enabled: boolean; interval_seconds: number; notify_existing_on_first_run: boolean; seller_checks?: boolean };
  notifications: {
    enabled: boolean;
    min_price_eur: number | null;
    max_price_eur: number | null;
    allowed_price_types: string[];
    include_keywords: string[] | null;
    exclude_keywords: string[] | null;
    exclude_reserved: boolean;
    exclude_promoted: boolean;
    notify_on_price_drop: boolean;
    min_price_drop_eur: number;
    max_alert_age_minutes: number;
  };
}
// Ready says the account has a chat alerts can go to. The rest is the shared bot, which only admins get.
// ready: alerts can go somewhere; chat and email say where (#33). An older server doesn't say.
export interface TelegramInfo { ready: boolean; chat?: boolean; email?: boolean; token_configured: boolean; token_state: '' | 'none' | 'saved' | 'unreadable'; bot: string; linked_chats: number; blocked_chats: number }
export interface TelegramLink { state: 'none' | 'linked' | 'blocked'; first_name: string; bot: string }
export interface TelegramCode { url: string; qr: boolean[][]; expires_ms: number; ttl_ms?: number }
export interface SettingsView { id: string; config: Config; revision: number; telegram: TelegramInfo }
// Where a watch is in its cycle, as the server reports it. Read this, not the flags.
export type WatchState = 'paused' | 'stopped' | 'checking' | 'queued' | 'waiting';
// What a status badge can show: a watch's state, or the settings page's own two (not saved yet, no status).
export type BadgeState = WatchState | 'new' | 'unavailable';
export interface RuntimeView {
  state: WatchState;
  monitor_enabled: boolean;
  notifications_enabled: boolean;
  busy: boolean;
  revision: number;
  products: number;
  sent_alerts: number;
  pending_alerts: number;
  next_poll_ms: number;
  last_success_ms: number;
  blocked_reason: string;
  last_error: string;
  last_action_error: string;
  last_result: { fetched: number; new: number; queued: number } | null;
}
export interface Watch extends SettingsView { status: RuntimeView }
export interface AICheck { percent: number; verdict: 'likely_scam' | 'suspicious' | 'looks_normal'; summary: string; reasons: string[]; ai_written_description: boolean; odd_details: string[]; model?: string; checked_ms: number }
export interface PhotoMatch { item_id: string; title: string; url: string; seller_name: string; seen_ms: number }
// One offer range of the price checker. kind stays the same in every language;
// label and explanation come in the request's language.
export interface PriceRange { kind: 'lowball' | 'good_deal' | 'fair'; label: string; low_cents: number; high_cents: number; explanation: string }
export interface ScamCheck {
  // rules: the keys of the rules that fired, in the order of reasons (internal/scam).
  level: 'none' | 'possible' | 'likely'; score: number; reasons: string[]; rules?: string[];
  percent?: number; source?: 'ai' | 'rules'; ai?: AICheck | null; photo_matches?: PhotoMatch[];
  seller: { name: string; checked: boolean; business: boolean; active_years: number | null; reviews: number | null; rating: number; verified: string[] };
}
export interface Deal {
  product: { id: string; title: string; description: string; url: string; price_cents: number | null; price_type: string; city: string; reserved: boolean; promoted: boolean };
  scam?: ScamCheck;
  facts: { family: string; model: string; edition: string; storage: string; condition?: string; extras: string[]; warnings: string[]; eligible: boolean };
  first_seen_ms: number; last_seen_ms: number; best_price_cents: number | null; saved_at_ms: number; saved_reason: string;
  at_target: boolean; good_deal: boolean; stale: boolean; comparable_count: number; median_cents: number | null; below_median_percent: number;
  // A bid listing's, which is never saved, alerted or compared (internal/deals BidInfo). bids and
  // highest_cents are null unless a listing page was read in the last hours.
  bid?: { low_start: boolean; in_reach: boolean; fixed_median_cents: number | null; new: boolean; bids: number | null; highest_cents: number | null };
}
export interface DealsView {
  at_target?: number;
  // The bid listings in reach the saved view shows after the saved deals; missing on an older server.
  bids?: number;
  items: Deal[]; total: number; saved: number; review: number; offset: number; has_more: boolean; truncated: boolean; assessed_ms: number;
  // The overview's only, and missing on an older server: the ruler's listings, cheapest first.
  market?: MarketListing[];
  // The deal rules the dashboard draws with (store.ViewRules); missing on an older server.
  rules?: ViewRules;
}
export interface ViewRules { good_deal_percent: number; too_good_percent: number; fresh_minutes: number; chance_days: number; chance_offer_percent: number; chance_floor_percent: number }
// The lowest asking price per day and what changed, for one product
// (GET /api/watches/{id}/history). Days are calendar days in Amsterdam,
// oldest first, the last one today.
export interface HistoryEvent {
  kind: 'found' | 'price_drop' | 'gone' | 'scam_hidden';
  at_ms: number; price_cents: number; previous_cents: number | null; title: string; city: string; item_id: string;
}
export interface PriceHistory {
  days: { day: string; lowest_cents: number | null }[];
  now_cents: number | null;
  lowest: { cents: number; day: string } | null;
  events: HistoryEvent[];
}
// The dashboard's week line (GET /api/week): the changes of the last days
// calendar days across the account's products, counted, and the newest of
// them with the product each belongs to. Gone listings don't count.
export interface WeekEvent extends HistoryEvent { watch_id: string; query: string }
export interface WeekView { days: number; found: number; price_drops: number; scam_hidden: number; events: WeekEvent[] }
// One listing on the dashboard's ruler: on sale now at a fixed price, and
// comparable with the best pick.
// scam: its check, when that found something; missing on an older server.
export interface MarketListing { id: string; title: string; url: string; city: string; price_cents: number; first_seen_ms: number; scam?: ScamCheck }
export interface DashboardView {
  watches: Watch[];
  defaults: Config;
  telegram: TelegramInfo;
  shared: { next_request_ms: number; blocked_reason: string; last_error: string; gap_seconds: number };
  // How many products the account may follow at a time; null for an admin (#15).
  limit: number | null;
}
// GET /api/ai: the AI scam check card. model is what the checks use: the
// admin's choice, else default_model (AI_MODEL, or gpt-6-luna); PUT
// /api/ai/model changes it. priced says AI_PRICES has it. Money is in
// millionths of a dollar. pause_reason says why the checks are paused:
// budget, spend_limit, bad_key or error.
export interface AIStatus {
  available: boolean; key: 'none' | 'saved' | 'unreadable'; key_hint: string; model: string; default_model: string; priced: boolean;
  budget_micro_usd: number; calls_today: number; spent_today_micro_usd: number; calls_month: number; spent_month_micro_usd: number;
  last_check_ms: number; paused_until_ms: number; pause_reason: '' | 'budget' | 'spend_limit' | 'bad_key' | 'error'; last_error: string;
}
export interface Account { email: string; role: 'admin' | 'user'; language?: Lang }
export interface Session { required: boolean; authenticated: boolean; account?: Account | null;
  // Whether the server sends email (MAIL_ENABLED). While it is off, sign-up
  // signs in at once and nothing offers a link by email. GET /api/session
  // always says; a missing field means on (an older server).
  mail?: boolean;
  // The model of the AI scam check, for the homepage's example.
  // Missing on an older server, or one without the AI check.
  ai_model?: string;
  // After signing in restored a deleted account (#17).
  restored?: { products: number; kept_archived: number };
  // After the sign-up's code or link (#18): the product and the MCP answer
  // from the landing page, so a link opened in another browser carries on too.
  prompt?: string; mcp?: boolean }
// The Gebruikers page, for admins (GET /api/admin/accounts). Times are Unix
// ms; accounts come newest first. you marks the admin's own account.
export interface AdminAccount {
  id: string; email: string; role: 'admin' | 'user'; language: Lang; you: boolean;
  created_ms: number; last_sign_in_ms: number | null;
  products: number; active_products: number; sessions: number;
  blocked_ms: number | null; deleted_ms: number | null;
  // A new address that waits for its link (#17).
  pending_email: string | null;
}
// A sign-up whose code or link hasn't been used yet (#18).
export interface PendingSignup { email: string; started_ms: number; expires_ms: number }
export interface AdminAccountsView { accounts: AdminAccount[]; pending_signups: PendingSignup[] }
// The admin's Scrapers page (store.AdminScrapersView). Times are Unix milliseconds, 0 for none.
// A working scraper is searching now, waits for its next search (working), or was told to wait
// after a failed search (waiting); products is how many of its places are taken. A stopped one keeps its place.
// searches_day is -1 when the search log could not be read.
export interface AdminScraper { id: string; state: 'searching' | 'working' | 'waiting' | 'standby' | 'stopped' | 'gone'; query: string; products: number; next_request_ms: number; last_seen_ms: number; reason: string }
// A product's search or a price check: a scraper is on it now, it goes first (queued), it is due at next_ms, or it is paused.
export interface AdminSearch { query: string; email: string; price_check: boolean; state: 'now' | 'queued' | 'due' | 'paused'; scraper: string; next_ms: number }
export interface AdminScrapersView { scrapers: AdminScraper[]; working: number; products: number; capacity: number; per_scraper: number; check_seconds: number; interval_seconds: number; searches_day: number; searches: AdminSearch[]; more_searches: number }
// The deal rules every product follows (config.DealRules), on the admin's Dealregels page.
export interface DealRules {
  bid_from: boolean; fake_price_cents: number; compare: 'exact' | 'model'; min_comparables: number; good_deal_percent: number; too_good_percent: number;
  count_promoted: boolean; fresh_minutes: number; cheapest_rounds: boolean;
  wanted: string[]; wanted_text: string[]; damage: string[]; rental: string[]; accessories_off: string[]; accessory_words: string[];
  chance_days: number; chance_offer_percent: number; chance_floor_percent: number;
}
// GET /api/admin/deal-rules (store.DealRulesView). version is the ID of the save that holds, "" for the defaults.
export interface DealRulesView {
  rules: DealRules; version: string; defaults: DealRules;
  history: { id: string; saved_ms: number; email: string; rules: DealRules }[];
  accessories: string[];
  products: { id: string; query: string; email: string; enabled: boolean; listings: number }[];
}
export interface TrialListing { id: string; title: string; url: string; price_cents: number; first_seen_ms: number }
// What one set of rules makes of a product's listings (deals.Trial). effects are keyed by rule.
export interface Trial {
  seen: number; product: number; priced: number; deals: number; days: number; per_day: number;
  effects: Record<string, number>; words: Record<string, Record<string, number>>; kinds: Record<string, number>;
  examples: Record<string, TrialListing[]>; market: { prices: number[]; median_cents: number } | null;
}
// POST /api/admin/deal-rules/try (store.DealRulesTrial): the rules that hold (before) against the page's (after).
export interface DealRulesTrial {
  product: string; before: Trial; after: Trial; changes: { new: TrialListing[]; gone: TrialListing[] };
  products: { id: string; query: string; before: number; after: number }[];
}
export type API = <T>(path: string, method?: string, body?: unknown) => Promise<T>;
export type Task = (action: () => Promise<void>) => Promise<void>;
export const watchPath = (id: string) => '/api/watches/' + encodeURIComponent(id);
