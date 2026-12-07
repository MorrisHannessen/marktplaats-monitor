import type { Config } from './types';
import { messages, type Lang } from './i18n';
import { currentLang } from './router';

export type Tab = 'search' | 'monitor' | 'notifications';
type Path = { [S in keyof Config]-?: `${S}.${keyof NonNullable<Config[S]> & string}` }[keyof Config];
// A field's id names its words in the dictionary (i18n/fields.ts).
type FieldID = keyof typeof messages.nl.fields.field;
// What a field is, in any language: options are the values of a select.
interface FieldShape {
  id: FieldID; path: Path; tab: Tab;
  kind?: 'nullable' | 'number' | 'distance' | 'datetime' | 'lines' | 'ids' | 'json';
  type?: string; min?: number; max?: number; step?: number; required?: boolean;
  maxLength?: number; pattern?: string; options?: string[]; rows?: number;
}
// A field with its words in one language, as the editor shows it.
export interface FieldSpec extends Omit<FieldShape, 'options'> {
  label: string; help?: string; placeholder?: string; options?: [string, string][];
}
const money = { kind: 'nullable', type: 'number', min: 0, max: 999999999.99, step: 0.01 } as const;
export const fields: FieldShape[] = [
  { id: 'message-mode', path: 'messaging.mode', tab: 'notifications', options: ['off', 'drafts'] },
  { id: 'message-template', path: 'messaging.template', tab: 'notifications', rows: 4, maxLength: 1500 },
  { id: 'message-age', path: 'messaging.max_age_minutes', tab: 'notifications', kind: 'number', type: 'number', min: 1, max: 10080, step: 1, required: true },
  { id: 'discovery', path: 'search.discovery', tab: 'search', options: ['deals', 'manual'] },
  { id: 'query', path: 'search.query', tab: 'search', required: true, maxLength: 300 },
  { id: 'parent-category', path: 'search.parent_category_id', tab: 'search', kind: 'nullable', type: 'number', min: 1, step: 1 },
  { id: 'child-category', path: 'search.category_id', tab: 'search', kind: 'nullable', type: 'number', min: 1, step: 1 },
  { id: 'search-min', path: 'search.min_price_eur', tab: 'search', ...money },
  { id: 'search-max', path: 'search.max_price_eur', tab: 'search', ...money },
  { id: 'postcode', path: 'search.postcode', tab: 'search', maxLength: 7, pattern: '[0-9]{4} ?[a-zA-Z]{2}' },
  { id: 'distance', path: 'search.distance_meters', tab: 'search', kind: 'distance', type: 'number', min: 0.001, step: 0.001 },
  { id: 'sort-by', path: 'search.sort_by', tab: 'search', options: ['SORT_INDEX', 'PRICE', 'OPTIMIZED', 'LOCATION'] },
  { id: 'sort-order', path: 'search.sort_order', tab: 'search', options: ['DECREASING', 'INCREASING'] },
  { id: 'limit', path: 'search.limit', tab: 'search', kind: 'number', type: 'number', min: 1, max: 100, step: 1, required: true },
  { id: 'offset', path: 'search.offset', tab: 'search', kind: 'number', type: 'number', min: 0, max: 5000, step: 1, required: true },
  { id: 'offered-since', path: 'search.offered_since', tab: 'search', kind: 'datetime', type: 'datetime-local', step: 1 },
  { id: 'attribute-ids', path: 'search.attribute_ids', tab: 'search', kind: 'ids' },
  { id: 'attribute-keys', path: 'search.attribute_keys', tab: 'search', kind: 'lines', rows: 2 },
  { id: 'attribute-ranges', path: 'search.attribute_ranges', tab: 'search', kind: 'lines', rows: 2 },
  { id: 'extra-params', path: 'search.extra_params', tab: 'search', kind: 'json', rows: 4 },
  { id: 'seller-checks', path: 'monitor.seller_checks', tab: 'monitor', type: 'checkbox' },
  { id: 'notify-existing', path: 'monitor.notify_existing_on_first_run', tab: 'monitor', type: 'checkbox' },
  { id: 'notifications-enabled', path: 'notifications.enabled', tab: 'notifications', type: 'checkbox' },
  { id: 'notify-min', path: 'notifications.min_price_eur', tab: 'notifications', ...money },
  { id: 'notify-max', path: 'notifications.max_price_eur', tab: 'search', ...money, min: 0.01 },
  { id: 'show-reserved', path: 'search.include_reserved', tab: 'search', type: 'checkbox' },
  { id: 'include', path: 'notifications.include_keywords', tab: 'notifications', kind: 'lines', rows: 3 },
  { id: 'exclude', path: 'notifications.exclude_keywords', tab: 'notifications', kind: 'lines', rows: 3 },
  { id: 'skip-reserved', path: 'notifications.exclude_reserved', tab: 'notifications', type: 'checkbox' },
  { id: 'skip-promoted', path: 'notifications.exclude_promoted', tab: 'notifications', type: 'checkbox' },
  { id: 'notify-drops', path: 'notifications.notify_on_price_drop', tab: 'notifications', type: 'checkbox' },
  { id: 'price-drop', path: 'notifications.min_price_drop_eur', tab: 'notifications', ...money, kind: 'number', min: 0.01, required: true },
  { id: 'alert-age', path: 'notifications.max_alert_age_minutes', tab: 'notifications', kind: 'number', type: 'number', min: 1, max: 10080, step: 1, required: true },
];
type FieldWords = { label: string; help?: string; placeholder?: string; options?: Record<string, string> };
const withWords = (lang: Lang): FieldSpec[] => fields.map(field => {
  const words: FieldWords = messages[lang].fields.field[field.id];
  return { ...field, label: words.label, help: words.help, placeholder: words.placeholder, options: field.options?.map(value => [value, words.options?.[value] ?? value]) };
});
const specs: Record<Lang, FieldSpec[]> = { nl: withWords('nl'), en: withWords('en') };
// The fields with their labels, help and options in lang.
export const fieldsFor = (lang: Lang) => specs[lang];

// The first message to a seller on Marktplaats, so Dutch in both languages.
// i18n-ignore: the default message goes to Dutch sellers on Marktplaats, so it is Dutch in both languages
const defaultMessaging = { mode: 'off', template: 'Hallo, is {title} nog beschikbaar? Ik heb interesse.', max_age_minutes: 60 } as const;
export type Draft = Record<string, string | boolean>;
export class FieldError extends Error { constructor(public field: string, message: string) { super(message); } }
export function categoryFor(config: Config) {
  const s = config.search;
  return s.parent_category_id === null && s.category_id === null ? 'any' : s.parent_category_id === 356 && s.category_id === 2954 ? 'ps5' : s.parent_category_id === 356 && s.category_id === 2952 ? 'games' : 'custom';
}
export function toDraft(config: Config): Draft {
  config = { ...config, messaging: config.messaging ?? { ...defaultMessaging } };
  const draft: Draft = {};
  for (const field of fields) {
    const [section, key] = field.path.split('.');
    let value = (config[section as keyof Config] as unknown as Record<string, unknown>)[key];
    if (field.id === 'discovery') value = value || 'deals';
		if (field.type === 'checkbox') { draft[field.id] = Boolean(value); continue; }
    if (field.kind === 'json') value = JSON.stringify(value || {}, null, 2);
    if (field.kind === 'lines') value = ((value || []) as string[]).join('\n');
    if (field.kind === 'ids') value = ((value || []) as number[]).join(', ');
    if (field.kind === 'distance') value = value === null ? '' : Number(value) / 1000;
    if (field.kind === 'datetime' && value) {
      const date = new Date(String(value));
      value = new Date(date.getTime() - date.getTimezoneOffset() * 60000).toISOString().slice(0, 19);
    }
    draft[field.id] = String(value ?? '');
  }
  draft['fixed-price'] = config.notifications.allowed_price_types.includes('FIXED');
  draft['bid-price'] = config.notifications.allowed_price_types.includes('MIN_BID');
  return draft;
}
// The config a draft describes. A FieldError names the first field that is
// wrong, with its message in lang.
export function fromDraft(base: Config, draft: Draft, telegramReady: boolean, lang: Lang = currentLang()): Config {
  const e = messages[lang].fields.errors;
  const config = structuredClone(base);
  config.messaging ??= { ...defaultMessaging };
  for (const field of fields) {
    const text = String(draft[field.id] ?? '').trim();
    let value: unknown = text;
		if (field.type === 'checkbox') value = Boolean(draft[field.id]);
    else {
      if (field.required && !text) throw new FieldError(field.id, e.required);
      if (field.type === 'number' && text) {
        const number = Number(text);
        if (!Number.isFinite(number) || (field.min !== undefined && number < field.min) || (field.max !== undefined && number > field.max)) throw new FieldError(field.id, e.number(field.min, field.max));
        if (field.step && Math.abs((number - (field.min ?? 0)) / field.step - Math.round((number - (field.min ?? 0)) / field.step)) > 0.0001) throw new FieldError(field.id, e.step(field.step));
      }
      if (field.pattern && text && !new RegExp(`^(?:${field.pattern})$`).test(text)) throw new FieldError(field.id, e.postcode);
      if (field.maxLength && text.length > field.maxLength) throw new FieldError(field.id, e.maxLength(field.maxLength));
      switch (field.kind) {
        case 'nullable': value = text === '' ? null : Number(text); break;
        case 'number': value = Number(text); break;
        case 'distance': value = text === '' ? null : Math.round(Number(text) * 1000); break;
        case 'datetime': {
          if (text && Number.isNaN(new Date(text).getTime())) throw new FieldError(field.id, e.datetime);
          value = text ? new Date(text).toISOString() : ''; break;
        }
        case 'lines': value = text.split('\n').map(v => v.trim()).filter(Boolean); break;
        case 'ids': value = text ? text.split(',').map(v => {
          if (!/^\d+$/.test(v.trim()) || !Number.isSafeInteger(Number(v)) || Number(v) <= 0) throw new FieldError(field.id, e.ids);
          return Number(v);
        }) : []; break;
        case 'json':
          try { value = JSON.parse(text || '{}'); } catch { throw new FieldError(field.id, e.json); }
          if (!value || Array.isArray(value) || typeof value !== 'object' || Object.values(value).some(v => !Array.isArray(v) || v.some(x => typeof x !== 'string'))) throw new FieldError(field.id, e.jsonShape);
      }
    }
    const [section, key] = field.path.split('.');
    (config[section as keyof Config] as unknown as Record<string, unknown>)[key] = value;
  }
  config.notifications.allowed_price_types = [draft['fixed-price'] && 'FIXED', draft['bid-price'] && 'MIN_BID'].filter(Boolean) as string[];
  if (config.messaging.mode === 'drafts') {
    if (!config.messaging.template.trim()) throw new FieldError('message-template', e.template);
    if (/[{}]/.test(config.messaging.template.replace(/\{(title|price|city)\}/g, ''))) throw new FieldError('message-template', e.placeholders);
    if (config.search.discovery === 'deals' && config.notifications.max_price_eur === null) throw new FieldError('notify-max', e.draftsNeedMax);
  }
  for (const [section, id] of [['search', 'search-max'], ['notifications', 'notify-max']] as const) {
    const v = config[section];
    if (v.min_price_eur !== null && v.max_price_eur !== null && v.min_price_eur > v.max_price_eur) throw new FieldError(id, e.minAboveMax);
  }
  if ((config.search.distance_meters !== null || config.search.sort_by === 'LOCATION') && !config.search.postcode) throw new FieldError('postcode', e.postcodeNeeded);
  if (config.search.category_id !== null && config.search.parent_category_id === null) throw new FieldError('parent-category', e.parentNeeded);
  if (!config.notifications.allowed_price_types.length) throw new FieldError('fixed-price', e.priceType);
  if (config.notifications.enabled && !telegramReady) throw new FieldError('notifications-enabled', e.telegram);
  if (config.search.discovery !== 'manual' && config.notifications.enabled && config.notifications.max_price_eur === null) throw new FieldError('notify-max', e.alertPrice);
  return config;
}
