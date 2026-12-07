import { messages, type Lang } from './i18n';

// The Koopregels (#76): what the AI buyer may do on its own, per product and
// per account. The types mirror internal/config/buy_rules.go (version 1):
// amounts in cents, null where the server has it. The page always sends the
// whole rules, so a field the page doesn't show is never lost.

export type BuyMode = 'off' | 'ask' | 'auto';
export type Opening = 'percent' | 'lowball' | 'good_deal' | 'fair';
export type ScamStop = 'possible' | 'likely' | 'percent';
export type Day = 'mon' | 'tue' | 'wed' | 'thu' | 'fri' | 'sat' | 'sun';
export const days: Day[] = ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun'];
export const openings: Opening[] = ['good_deal', 'fair', 'lowball', 'percent'];
export const scamStops: ScamStop[] = ['possible', 'likely', 'percent'];

export interface BuyRules {
  version: number; mode: BuyMode;
  price: { opening: Opening; opening_percent: number; max_cents: number | null; step_cents: number };
  bid_listings: { allowed: boolean; max_cents: number | null };
  pickup: { allowed: boolean; max_km: number };
  shipping: { allowed: boolean; max_cost_cents: number; only_with_buyer_protection: boolean };
  pay_without_yes: boolean;
  scam: { stop_from: ScamStop; stop_percent: number | null };
  negotiations: { max_open: number; stop_others_on_deal: boolean };
  tone: string;
}
export interface BuyRulesView { rules: BuyRules; revision: number; defaults: BuyRules }
export interface PickupTime { day: Day; from: string; to: string }
export interface BuyerAccount {
  version: number; first_name: string; pickup_times: PickupTime[];
  spend_cap_day_cents: number | null; spend_cap_week_cents: number | null;
  // The user's own details (#151): never to the AI, only for the guard.
  phone?: string; street?: string; postcode?: string;
}
export interface BuyerAccountView { settings: BuyerAccount; revision: number; defaults: BuyerAccount }

// The server's limits (buy_rules.go).
export const limits = { maxCents: 10_000_000, maxShippingCents: 100_000, minStep: 100, maxStep: 100_000, maxKm: 300, maxOpen: 10, tone: 200, firstName: 40, pickupTimes: 21, street: 80 };

// Euro text from a field into cents: empty is null ("no limit"); "12", "12,5",
// "12,50" and "12.50" are amounts. Anything else, such as "1.250", "12,555" or
// "abc", is unreadable: undefined, never null, so a typo can't lift a limit.
export function euroToCents(text: string): number | null | undefined {
  const trimmed = text.trim();
  if (trimmed === '') return null;
  // A bare € isn't empty: it's no amount, never "no limit".
  const value = trimmed.replace(/^€\s*/, '');
  const match = /^(\d{1,9})(?:[.,](\d{1,2}))?$/.exec(value);
  if (!match) return undefined;
  return Number(match[1]) * 100 + Number((match[2] ?? '').padEnd(2, '0'));
}
// Cents as the text of a field: whole euros without decimals, else two, with
// the language's decimal mark.
export function centsToEuro(cents: number | null, lang: Lang): string {
  if (cents === null) return '';
  const euros = Math.floor(cents / 100), rest = cents % 100;
  return rest === 0 ? String(euros) : `${euros}${lang === 'en' ? '.' : ','}${String(rest).padStart(2, '0')}`;
}
// A whole number from a field, or undefined.
export function wholeNumber(text: string): number | undefined {
  const value = text.trim();
  return /^\d{1,6}$/.test(value) ? Number(value) : undefined;
}

// The fields of the rules form, by id. A server error's code names one.
export type RulesField = 'buy-mode' | 'buy-opening' | 'buy-opening-percent' | 'buy-max' | 'buy-step' | 'buy-bid-max' | 'buy-pickup' | 'buy-pickup-km'
  | 'buy-shipping-cost' | 'buy-pay' | 'buy-scam-percent' | 'buy-max-open' | 'buy-tone';
export type AccountField = 'buyer-first-name' | 'buyer-pickup-times' | 'buyer-cap-day' | 'buyer-cap-week' | 'buyer-phone' | 'buyer-street' | 'buyer-postcode';
const fieldOfCode: Record<string, RulesField | AccountField> = {
  'buy.mode': 'buy-mode', 'buy.opening': 'buy-opening', 'buy.opening_percent': 'buy-opening-percent', 'buy.max_price': 'buy-max', 'buy.auto_needs_max': 'buy-max',
  'buy.step': 'buy-step', 'buy.bid_max': 'buy-bid-max', 'buy.pickup_km': 'buy-pickup-km', 'buy.auto_needs_delivery': 'buy-pickup', 'buy.shipping_cost': 'buy-shipping-cost',
  'buy.pay_needs_shipping': 'buy-pay', 'buy.pay_needs_cap': 'buy-pay', 'buy.scam': 'buy-scam-percent', 'buy.max_open': 'buy-max-open', 'buy.tone': 'buy-tone',
  'buy.first_name': 'buyer-first-name', 'buy.pickup_times': 'buyer-pickup-times', 'buy.pickup_time': 'buyer-pickup-times', 'buy.spend_cap': 'buyer-cap-week', 'buy.cap_in_use': 'buyer-cap-week',
  'buy.phone': 'buyer-phone', 'buy.street': 'buyer-street', 'buy.postcode': 'buyer-postcode',
};
// The field a server error is about. buy.text is about the one text field of each form.
export const fieldOf = (code: unknown, form: 'rules' | 'account'): string | undefined =>
  code === 'buy.text' ? form === 'rules' ? 'buy-tone' : 'buyer-first-name' : typeof code === 'string' ? fieldOfCode[code] : undefined;

export class BuyFieldError extends Error {
  constructor(readonly field: string, message: string) { super(message); }
}

// What the rules form holds: the rules, with the amounts and numbers as typed.
export interface RulesDraft {
  rules: BuyRules;
  openingPercent: string; max: string; step: string; bidMax: string; km: string; shippingCost: string; scamPercent: string; maxOpen: string;
}
export const rulesDraft = (rules: BuyRules, lang: Lang): RulesDraft => ({
  rules: structuredClone(rules),
  openingPercent: String(rules.price.opening_percent), max: centsToEuro(rules.price.max_cents, lang), step: centsToEuro(rules.price.step_cents, lang),
  bidMax: centsToEuro(rules.bid_listings.max_cents, lang), km: String(rules.pickup.max_km), shippingCost: centsToEuro(rules.shipping.max_cost_cents, lang),
  scamPercent: rules.scam.stop_percent === null ? '' : String(rules.scam.stop_percent), maxOpen: String(rules.negotiations.max_open),
});
// A line break or another character the server refuses (buy.text, Go's
// cleanText): controls (Cc), format characters (Cf, such as a soft hyphen, a
// zero-width space or a direction mark) and line and paragraph separators,
// except the zero-width (non-)joiner that some scripts and emoji need.
const refused = new RegExp('[\\p{Cc}\\p{Cf}\\p{Zl}\\p{Zp}]', 'u');
const joiners = new Set([0x200c, 0x200d]);
export const hasControl = (text: string) => [...text].some(char => !joiners.has(char.codePointAt(0)!) && refused.test(char));
const control = { test: hasControl };

// The draft's text for each field it can't read.
const draftKey: Partial<Record<RulesField, Exclude<keyof RulesDraft, 'rules'>>> = {
  'buy-opening-percent': 'openingPercent', 'buy-max': 'max', 'buy-step': 'step', 'buy-bid-max': 'bidMax', 'buy-pickup-km': 'km',
  'buy-shipping-cost': 'shippingCost', 'buy-scam-percent': 'scamPercent', 'buy-max-open': 'maxOpen',
};
// Off, the limits rest and can't be edited: a field that doesn't read takes
// what's saved, so Uit always saves. saved: the draft of the saved rules.
export function restingDraft(draft: RulesDraft, saved: RulesDraft, hasCap: boolean, lang: Lang): RulesDraft {
  const next: RulesDraft = { ...draft, rules: structuredClone(draft.rules) };
  for (let tries = 0; tries < 12; tries++) {
    try { rulesFrom(next, hasCap, lang); return next; }
    catch (failure) {
      if (!(failure instanceof BuyFieldError)) throw failure;
      const field = failure.field as RulesField;
      if (field === 'buy-tone' && next.rules.tone !== saved.rules.tone) { next.rules.tone = saved.rules.tone; continue; }
      const key = draftKey[field];
      if (key && next[key] !== saved[key]) { next[key] = saved[key]; continue; }
      // Percentage picked with a bad number: the saved scam stop comes back whole.
      if (field === 'buy-scam-percent' && next.rules.scam.stop_from !== saved.rules.scam.stop_from) { next.rules.scam = structuredClone(saved.rules.scam); continue; }
      // A saved bid max above a lowered max: the max goes back too.
      if (field === 'buy-bid-max' && next.max !== saved.max) { next.max = saved.max; continue; }
      return next;
    }
  }
  return next;
}

// The rules to send, checked like the server checks them, or a BuyFieldError
// about the first field that's wrong. hasCap: the account has a spend cap.
export function rulesFrom(draft: RulesDraft, hasCap: boolean, lang: Lang): BuyRules {
  const t = messages[lang].buyRules.errors;
  const fail = (field: RulesField, message: string): never => { throw new BuyFieldError(field, message); };
  const amount = (field: RulesField, text: string, max: number, message: string) => {
    const cents = euroToCents(text);
    if (cents === undefined) fail(field, t.amount);
    if (cents !== null && cents !== undefined && (cents < 1 || cents > max)) fail(field, message);
    return cents ?? null;
  };
  const r = structuredClone(draft.rules);
  const percent = wholeNumber(draft.openingPercent);
  if (r.price.opening === 'percent' && (percent === undefined || percent < 30 || percent > 100)) fail('buy-opening-percent', t.openingPercent);
  if (r.price.opening === 'percent') r.price.opening_percent = percent!;
  r.price.max_cents = amount('buy-max', draft.max, limits.maxCents, t.max);
  const step = amount('buy-step', draft.step, limits.maxStep, t.step);
  if (step === null || step < limits.minStep) fail('buy-step', t.step);
  r.price.step_cents = step!;
  if (r.bid_listings.allowed) {
    r.bid_listings.max_cents = amount('buy-bid-max', draft.bidMax, limits.maxCents, t.bidMax);
    if (r.bid_listings.max_cents !== null && r.price.max_cents !== null && r.bid_listings.max_cents > r.price.max_cents) fail('buy-bid-max', t.bidMax);
  } else if (r.bid_listings.max_cents !== null && r.price.max_cents !== null && r.bid_listings.max_cents > r.price.max_cents) {
    // Off, the field is hidden: a bid max above a lowered max would be refused.
    r.bid_listings.max_cents = null;
  }
  if (r.pickup.allowed) {
    const km = wholeNumber(draft.km);
    if (km === undefined || km < 1 || km > limits.maxKm) fail('buy-pickup-km', t.km);
    r.pickup.max_km = km!;
  }
  if (r.shipping.allowed) {
    const cost = euroToCents(draft.shippingCost);
    if (cost === undefined) fail('buy-shipping-cost', t.amount);
    if (cost === null || cost! > limits.maxShippingCents) fail('buy-shipping-cost', t.shippingCost);
    r.shipping.max_cost_cents = cost!;
  }
  if (r.scam.stop_from === 'percent') {
    const stop = wholeNumber(draft.scamPercent);
    if (stop === undefined || stop < 1 || stop > 100) fail('buy-scam-percent', t.scamPercent);
    r.scam.stop_percent = stop!;
  } else r.scam.stop_percent = null;
  const open = wholeNumber(draft.maxOpen);
  if (open === undefined || open < 1 || open > limits.maxOpen) fail('buy-max-open', t.maxOpen);
  r.negotiations.max_open = open!;
  r.tone = r.tone.trim();
  if (control.test(r.tone)) fail('buy-tone', t.text);
  if ([...r.tone].length > limits.tone) fail('buy-tone', t.tone(limits.tone));
  if (r.mode === 'auto' && r.price.max_cents === null) fail('buy-max', t.autoNeedsMax);
  if (r.mode === 'auto' && !r.pickup.allowed && !r.shipping.allowed) fail('buy-pickup', t.autoNeedsDelivery);
  if (r.pay_without_yes && !hasCap) fail('buy-pay', t.payNeedsCap);
  return r;
}

// What the account form holds.
export interface AccountDraft { firstName: string; times: PickupTime[]; day: string; week: string; phone: string; street: string; postcode: string }
export const accountDraft = (a: BuyerAccount, lang: Lang): AccountDraft => ({
  firstName: a.first_name, times: a.pickup_times.map(time => ({ ...time })), day: centsToEuro(a.spend_cap_day_cents, lang), week: centsToEuro(a.spend_cap_week_cents, lang),
  phone: a.phone ?? '', street: a.street ?? '', postcode: a.postcode ?? '',
});
// The guard has something of the user's own to look for.
export const hasOwn = (a: BuyerAccount | null | undefined) => !!(a?.phone || a?.street || a?.postcode);
// The own details from their fields, checked like the server does.
function ownFrom(draft: AccountDraft, lang: Lang): Pick<BuyerAccount, 'phone' | 'street' | 'postcode'> {
  const t = messages[lang].buyRules.errors;
  const phone = draft.phone.trim(), street = draft.street.trim().split(/\s+/).join(' ');
  let postcode = draft.postcode.replace(/\s+/g, '').toUpperCase();
  if (postcode.length === 6) postcode = `${postcode.slice(0, 4)} ${postcode.slice(4)}`;
  // A Dutch number: 0 and nine digits, or +31 or 0031 and nine.
  const all = phone.replace(/\D/g, '');
  if (phone && (!/^\+?[0-9][0-9 ()-]{7,22}$/.test(phone) || !/^(?:0|31|0031)[1-9][0-9]{8}$/.test(all) || phone.startsWith('+') !== all.startsWith('31'))) throw new BuyFieldError('buyer-phone', t.phone);
  if (street && (control.test(street) || [...street].length > limits.street || !/\p{L}.*[0-9]|[0-9].*\p{L}/u.test(street) || (street.match(/[\p{L}\p{N}]/gu) ?? []).length < 3)) throw new BuyFieldError('buyer-street', t.street(limits.street));
  if (postcode && !/^[1-9][0-9]{3} [A-Z]{2}$/.test(postcode)) throw new BuyFieldError('buyer-postcode', t.postcode);
  return { phone, street, postcode };
}
// The spend cap per day and per week from their fields, checked.
export function capsFrom(day: string, week: string, lang: Lang): Pick<BuyerAccount, 'spend_cap_day_cents' | 'spend_cap_week_cents'> {
  const t = messages[lang].buyRules.errors;
  const read = (field: AccountField, text: string) => {
    const cents = euroToCents(text);
    if (cents === undefined) throw new BuyFieldError(field, t.amount);
    if (cents !== null && (cents < 1 || cents > limits.maxCents)) throw new BuyFieldError(field, t.cap);
    return cents;
  };
  const caps = { spend_cap_day_cents: read('buyer-cap-day', day), spend_cap_week_cents: read('buyer-cap-week', week) };
  if (caps.spend_cap_day_cents !== null && caps.spend_cap_week_cents !== null && caps.spend_cap_week_cents < caps.spend_cap_day_cents) throw new BuyFieldError('buyer-cap-week', t.cap);
  return caps;
}
export function accountFrom(base: BuyerAccount, draft: AccountDraft, lang: Lang): BuyerAccount {
  const t = messages[lang].buyRules.errors;
  const firstName = draft.firstName.trim();
  if (control.test(firstName)) throw new BuyFieldError('buyer-first-name', t.text);
  if ([...firstName].length > limits.firstName) throw new BuyFieldError('buyer-first-name', t.firstName(limits.firstName));
  if (draft.times.length > limits.pickupTimes) throw new BuyFieldError('buyer-pickup-times', t.pickupTimes(limits.pickupTimes));
  const clock = /^([01][0-9]|2[0-3]):[0-5][0-9]$/;
  draft.times.forEach((time, index) => {
    // The error goes on the time that's wrong: an empty Van on Van, else on Tot.
    if (!clock.test(time.from)) throw new BuyFieldError(`buyer-time-${index}-from`, t.pickupTime);
    if (!clock.test(time.to) || time.from >= time.to) throw new BuyFieldError(`buyer-time-${index}-to`, t.pickupTime);
  });
  return { ...base, first_name: firstName, pickup_times: draft.times.map(time => ({ ...time })), ...capsFrom(draft.day, draft.week, lang), ...ownFrom(draft, lang) };
}
// After a 409: what was typed stays, and every field left alone takes what's
// saved now, so saving again doesn't undo the other save. before: the account
// the draft started from.
export function rebaseAccount(draft: AccountDraft, before: BuyerAccount, fresh: BuyerAccount, lang: Lang): AccountDraft {
  const was = accountDraft(before, lang), now = accountDraft(fresh, lang);
  return {
    firstName: draft.firstName === was.firstName ? now.firstName : draft.firstName,
    times: JSON.stringify(draft.times) === JSON.stringify(was.times) ? now.times : draft.times,
    day: draft.day === was.day ? now.day : draft.day,
    week: draft.week === was.week ? now.week : draft.week,
    phone: draft.phone === was.phone ? now.phone : draft.phone,
    street: draft.street === was.street ? now.street : draft.street,
    postcode: draft.postcode === was.postcode ? now.postcode : draft.postcode,
  };
}
export const hasCap = (a: BuyerAccount | null | undefined) => !!a && (a.spend_cap_day_cents !== null || a.spend_cap_week_cents !== null);
