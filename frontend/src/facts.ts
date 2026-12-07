import type { Lang } from './i18n';

// Every fact the pages behind the footer links need, in one place. While a
// value is empty, the page shows its placeholder instead, for example [naam]
// (the placeholders are in i18n/site.tsx). A fact that is written differently
// in Dutch and in English, such as a country, has both.
// The release workflow runs scripts/check-facts.ts, which fails while any value
// is empty, so the pages can't reach the server unfilled. main keeps building.
type Both = Record<Lang, string>;
export const site = {
  // Who runs the service (AVG article 13, article 3:15d BW).
  name: 'Marktplaats Monitor', // i18n-ignore: the service's name
  address: 'Nederland', // i18n-ignore: no street address published yet
  // Empty when there is no KvK number: set kvkNone to true then.
  kvk: '',
  kvkNone: true,
  // One address for everything, and a mailbox that receives it.
  email: 'contact@marktplaats-monitor.com',
  // The day the privacy policy and the terms apply from, each as YYYY-MM-DD;
  // the pages write them out in their language. Version 2 of both (#101,
  // the AI buyer) applies from the day it goes live, not the day it was
  // merged: fill in the release day when releasing (docs/OPERATIONS.md,
  // Release checklist). Version 1 applied from 2026-11-12.
  privacyDate: '2026-11-22',
  termsDate: '2026-11-22',
  // Sends the email (#16).
  emailProvider: 'Lettermint', // i18n-ignore: a company name
  emailProviderCountry: { nl: 'Nederland', en: 'the Netherlands' } as Both, // i18n-ignore: a fact in both languages
  // Reads listings along for the scam check (#32).
  aiProvider: 'OpenAI', // i18n-ignore: a company name
  aiProviderCountry: { nl: 'de Verenigde Staten', en: 'the United States' } as Both, // i18n-ignore: a fact in both languages
  // Why sending listings there is allowed, for example "het EU-VS Data Privacy
  // Framework" / "the EU-US Data Privacy Framework", or "de
  // standaardcontractbepalingen van de Europese Commissie" / "the European
  // Commission's standard contractual clauses".
  aiTransferBasis: { nl: 'de standaardcontractbepalingen van de Europese Commissie', en: "the European Commission's standard contractual clauses" } as Both, // i18n-ignore: a fact in both languages
  // Where the encrypted backups go (#26).
  backupProvider: 'Hetzner', // i18n-ignore: a company name
  backupCountry: { nl: 'Duitsland', en: 'Germany' } as Both, // i18n-ignore: a fact in both languages
};

export type Fact = Exclude<keyof typeof site, 'kvkNone'>;
// The facts that are a date.
export const dates = ['privacyDate', 'termsDate'] as const;
const facts: Fact[] = ['name', 'address', 'kvk', 'email', 'privacyDate', 'termsDate', 'emailProvider', 'emailProviderCountry', 'aiProvider', 'aiProviderCountry', 'aiTransferBasis', 'backupProvider', 'backupCountry'];

// A fact in lang, or '' while it is empty.
export function factIn(key: Fact, lang: Lang): string {
  const value = site[key];
  return typeof value === 'string' ? value : value[lang];
}

// The facts that are still empty, or not filled in for one of the languages,
// and a date not written as YYYY-MM-DD. The release check fails while there
// are any.
export function missingFacts(): string[] {
  const missing: string[] = [];
  for (const key of facts) {
    if (key === 'kvk' && site.kvkNone) continue;
    const value = site[key];
    if (typeof value === 'string') { if (!value) missing.push(key); continue; }
    for (const lang of Object.keys(value) as Lang[]) if (!value[lang]) missing.push(`${key}.${lang}`);
  }
  // i18n-ignore: for whoever releases, not for users
  for (const key of dates) if (site[key] && !/^\d{4}-\d{2}-\d{2}$/.test(site[key])) missing.push(`${key} (write it as YYYY-MM-DD)`);
  return missing;
}
