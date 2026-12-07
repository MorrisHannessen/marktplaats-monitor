import { createContext, useContext } from 'react';
import common from './common';
import landing from './landing';
import onboarding from './onboarding';
import howItWorks from './howItWorks';
import app from './app';
import dashboard from './dashboard';
import overview from './overview';
import deals from './deals';
import addProduct from './addProduct';
import first from './first';
import editor from './editor';
import fields from './fields';
import priceChecker from './priceChecker';
import negotiations from './negotiations';
import messaging from './messaging';
import telegram from './telegram';
import ai from './ai';
import site from './site';
import account from './account';
import users from './users';
import scrapers from './scrapers';
import dealRules from './dealRules';
import agents from './agents';
import buyRules from './buyRules';
import session from './session';
import reauth from './reauth';

// The app is written in Dutch and English (#29). Every text a user can see
// lives in the section files of this folder, one per screen; components read
// them with useT(). Dutch is the default.
export type Lang = 'nl' | 'en';
export const langs: readonly Lang[] = ['nl', 'en'];
export const defaultLang: Lang = 'nl';

const sections = { common, landing, onboarding, howItWorks, app, dashboard, overview, deals, addProduct, first, editor, fields, priceChecker, negotiations, messaging, telegram, ai, site, account, users, scrapers, dealRules, agents, buyRules, session, reauth };
export type Messages = { [K in keyof typeof sections]: (typeof sections)[K]['nl'] };
const build = (lang: Lang) => Object.fromEntries(Object.entries(sections).map(([name, section]) => [name, section[lang]])) as Messages;
export const messages: Record<Lang, Messages> = { nl: build('nl'), en: build('en') };

// The language of the page being shown; the app sets it from the URL.
export const LangContext = createContext<Lang>(defaultLang);
export const useLang = () => useContext(LangContext);
export const useT = () => messages[useLang()];

// The locale for Intl: dates and amounts.
export const localeOf = (lang: Lang) => lang === 'en' ? 'en-GB' : 'nl-NL';
