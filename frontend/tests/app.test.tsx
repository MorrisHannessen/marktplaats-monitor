import assert from 'node:assert/strict';
import { afterEach, test } from 'bun:test';
import { JSDOM } from 'jsdom';
import type { AdminAccount, AdminScrapersView, API, AIStatus, Config, DashboardView, DealRules, DealRulesView, DealsView, PriceHistory, RuntimeView, TelegramInfo, TelegramLink, Trial, Watch, WeekView } from '../src/types';
import { fromDraft, toDraft, FieldError } from '../src/fields';
import { APIError, createAPI } from '../src/api';
import type { BuyerAccount, BuyRules } from '../src/buyRulesForm';
import { useState } from 'react';
import type { Negotiation } from '../src/Negotiations';

const dom = new JSDOM('<!doctype html><html><body></body></html>', { url: 'http://localhost:8080', pretendToBeVisual: true });
Object.assign(globalThis, {
  window: dom.window, document: dom.window.document,
  HTMLElement: dom.window.HTMLElement, HTMLInputElement: dom.window.HTMLInputElement,
  MutationObserver: dom.window.MutationObserver,
  requestAnimationFrame: dom.window.requestAnimationFrame.bind(dom.window),
  // With motion on (a test that stubs matchMedia), the logo's eyes watch text fields.
  cancelAnimationFrame: dom.window.cancelAnimationFrame.bind(dom.window), HTMLTextAreaElement: dom.window.HTMLTextAreaElement,
  IS_REACT_ACT_ENVIRONMENT: true,
});
Object.defineProperty(globalThis, 'navigator', { value: dom.window.navigator, configurable: true });
dom.window.HTMLDialogElement.prototype.showModal = function () { this.open = true; };
dom.window.HTMLDialogElement.prototype.close = function () { this.open = false; };
// jsdom has no PointerEvent; the ruler reads pointerId and pointerType from it.
if (!('PointerEvent' in dom.window)) {
  class PointerEvent extends dom.window.MouseEvent {
    pointerId: number; pointerType: string;
    constructor(type: string, init: PointerEventInit = {}) { super(type, init); this.pointerId = init.pointerId ?? 0; this.pointerType = init.pointerType ?? 'mouse'; }
  }
  Object.assign(dom.window, { PointerEvent });
}
const { render, screen, waitFor, cleanup, fireEvent, act, within } = await import('@testing-library/react');
const { default: userEvent } = await import('@testing-library/user-event');
const { App } = await import('../src/App');
const { Deals } = await import('../src/Deals');
const { Ruler, rulerScale } = await import('../src/Ruler');
const { Questions } = await import('../src/Questions');
const { Messaging } = await import('../src/Messaging');
const { searchIdeas } = await import('../src/landingDemo');
const { Overview, useSnapshots } = await import('../src/Overview');
function OverviewWith({ api, ...props }: Omit<Parameters<typeof Overview>[0], 'snapshots' | 'visit' | 'api'> & { api: API }) {
  return <Overview {...props} api={api} snapshots={useSnapshots(api, props.data?.watches ?? [], props.online)} visit={null} />;
}
// The account menu at the foot of the sidebar: opens it and gives what's in it.
async function appMenu(user: ReturnType<typeof userEvent.setup>) {
  await user.click(screen.getByRole('button', { name: /^Menu, / }));
  return within(document.getElementById('app-menu')!);
}
// Profiel's Koppelingen group (admins): a row opens that connection's own page.
async function openConnection(user: ReturnType<typeof userEvent.setup>, name: 'Telegram-bot' | 'AI-scamcheck' | 'Marktplaats') {
  await user.click(await screen.findByRole('button', { name: 'Profiel', exact: true }));
  await user.click(await screen.findByRole('button', { name: new RegExp(`^${name} `) }));
}
const { resetNavigation } = await import('../src/router');
const { bidChances } = await import('../src/Bids');
const { mouseQuery } = await import('../src/device');
// Every test starts as a fresh page load at the homepage.
afterEach(() => { cleanup(); window.history.replaceState(null, '', '/'); resetNavigation(); window.localStorage.clear(); window.sessionStorage.clear(); });

test('price checker searches explicitly, shows evidence, and clears previous results on edits', async () => {
  const { PriceChecker } = await import('../src/PriceChecker');
  const user = userEvent.setup();
  const calls: unknown[] = [];
  const api: API = async <T,>(path: string, method = 'GET', body?: unknown) => {
    calls.push({ path, method, body });
    // The scraper is still searching when the page first asks.
    if (method === 'POST') return { id: 'job-1', status: 'running' } as T;
    return { id: 'job-1', status: 'done', result: { query: 'Mac mini M2', checked_ms: Date.now(), fetched: 5, excluded: 0, groups: [{ label: 'M2 256GB', items: [{ id: 'm1', title: 'Mac mini M2 used', url: 'https://www.marktplaats.nl/v/m1', price_cents: 30000 }], outliers: 0, median_cents: 30000, common: { low_cents: 28000, high_cents: 32000 }, ranges: ([['lowball', 'Bod'], ['good_deal', 'Goede deal'], ['fair', 'Eerlijke prijs']] as const).map(([kind, label]) => ({ kind, label, low_cents: 20000, high_cents: 25000, explanation: 'An offer guide.' })), note: '' }] } } as T;
  };
  render(<PriceChecker api={api} data={null} online />);
  assert.equal(calls.length, 0);
  await user.type(screen.getByLabelText('Wat wil je kopen?'), 'Mac mini M2');
  await user.click(screen.getByRole('button', { name: 'Prijzen checken' }));
  await screen.findByText('Bod');
  assert.ok(screen.getByText('Goede deal')); assert.ok(screen.getByText('Eerlijke prijs'));
  assert.deepEqual(calls, [{ path: '/api/price-check', method: 'POST', body: { query: 'Mac mini M2', bids: true } }, { path: '/api/price-check/job-1', method: 'GET', body: undefined }]);
  assert.equal(screen.getByRole('link', { name: /Mac mini M2 used/ }).getAttribute('href'), 'https://www.marktplaats.nl/v/m1');
  assert.ok(screen.getByText('Meestal'));
  await user.type(screen.getByLabelText('Wat wil je kopen?'), ' Pro');
  assert.equal(screen.queryByText('Bod'), null);
  assert.equal(calls.length, 2);
});

test('price checker exposes failures, empty results, and insufficient evidence without ranges', async () => {
  const { PriceChecker } = await import('../src/PriceChecker');
  const user = userEvent.setup(); let attempts = 0;
  const api: API = async <T,>() => {
    if (++attempts === 1) return { id: 'job-1', status: 'failed', error: 'Marktplaats search failed. Check the source status and try again later.' } as T;
    return { id: `job-${attempts}`, status: 'done', result: { query: 'PS5', checked_ms: Date.now(), fetched: 0, excluded: 0, groups: attempts === 2 ? [] : [{ label: 'PS5', items: [], outliers: 0, median_cents: null, common: null, ranges: [], note: 'At least 5 matching listings are needed.' }] } } as T;
  };
  render(<PriceChecker api={api} data={null} online />);
  await user.type(screen.getByLabelText('Wat wil je kopen?'), 'PS5');
  await user.click(screen.getByRole('button', { name: 'Prijzen checken' }));
  await screen.findByText('Marktplaats search failed. Check the source status and try again later.');
  await user.click(screen.getByRole('button', { name: 'Prijzen checken' }));
  await screen.findByText(/Geen bruikbare advertenties/);
  await user.click(screen.getByRole('button', { name: 'Prijzen checken' }));
  await screen.findByText('At least 5 matching listings are needed.');
  assert.equal(screen.queryByText('Bod'), null);
});
test('seller draft settings migrate defaults and validate templates', () => {
  const base = config(); const draft = toDraft(base);
  assert.equal(draft['message-mode'], 'off');
  draft['message-mode'] = 'drafts'; draft['message-template'] = 'Hallo, is {title} beschikbaar?'; draft['notify-max'] = '250';
  const result = fromDraft(base, draft, false);
  assert.equal(result.messaging?.mode, 'drafts'); assert.equal(result.notifications.enabled, false);
  draft['message-template'] = 'Hello {password}';
  assert.throws(() => fromDraft(base, draft, false), /invulvelden/);
});
test('message history explains unavailable sending and supports pause and cancellation', async () => {
  const user = userEvent.setup({document}); let paused = false; let cancelled = false;
  const api: API = async <T,>(path: string, method = 'GET', body?: unknown) => {
    if (path === '/api/marktplaats/account') return {configured:false,connected:false,name:'',status:'not_connected',reason:''} as T;
    if (path === '/api/messages/pause') { paused = (body as {paused:boolean}).paused; return {paused} as T; }
    if (path === '/api/messages/1/cancel') { cancelled = true; return {} as T; }
    assert.equal(path, '/api/messages'); assert.equal(method, 'GET');
    return {paused,reason:'',items:[{id:1,title:'PS5 listing',url:'https://www.marktplaats.nl/v/games/m1',body:'Is deze nog beschikbaar?',state:cancelled?'cancelled':'draft',reason:'',created_ms:Date.now(),expires_ms:Date.now()+60000}]} as T;
  };
  render(<Messaging api={api} />);
  await screen.findByText('Concept · niet verstuurd');
  assert.equal((screen.getByRole('button',{name:'Marktplaats koppelen'}) as HTMLButtonElement).disabled,true);
  assert.equal(screen.getByRole('link',{name:'Advertentie openen'}).getAttribute('href'),'https://www.marktplaats.nl/v/games/m1');
  await user.click(screen.getByRole('button',{name:'Concepten pauzeren'}));
  await screen.findByRole('button',{name:'Concepten hervatten'}); assert.equal(paused,true);
  await user.click(screen.getByRole('button',{name:'Concept annuleren'}));
  await screen.findByText('Concept geannuleerd.'); assert.equal(cancelled,true);
  assert.equal(screen.queryByRole('button',{name:'Bericht kopiëren'}),null);
});
test('disconnecting an account asks for confirmation first', async () => {
  const user = userEvent.setup({document}); let disconnected = false;
  const api: API = async <T,>(path: string) => {
    if (path === '/api/marktplaats/account') return {configured:true,connected:!disconnected,name:disconnected?'':'Karsten',status:disconnected?'not_connected':'connected',reason:''} as T;
    if (path === '/api/marktplaats/disconnect') { disconnected = true; return {} as T; }
    return {paused:disconnected,items:[]} as T;
  };
  render(<Messaging api={api} />);
  await user.click(await screen.findByRole('button',{name:'Account ontkoppelen'}));
  await user.click(screen.getByRole('button',{name:'Account houden'}));
  assert.equal(disconnected,false); assert.ok(screen.getByRole('button',{name:'Account ontkoppelen'}));
  await user.click(screen.getByRole('button',{name:'Account ontkoppelen'}));
  await user.click(screen.getByRole('button',{name:'Ontkoppelen'}));
  await screen.findByText(/Account ontkoppeld/); assert.equal(disconnected,true);
  assert.equal(screen.queryByRole('button',{name:'Account ontkoppelen'}),null);
});
test('sign-in gates the app and sign-out returns to it', async () => {
  const f = fixture(); f.control.requireSignIn = true; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { name: /Stop met eeuwig zoeken/ });
  assert.equal(f.requests.filter(r => r.path === '/api/watches').length, 0, 'no data requests before sign-in');
  assert.equal(screen.queryByRole('button', { name: 'Uitloggen' }), null);
  assert.equal(screen.queryByRole('navigation', { name: 'Hoofdmenu' }), null, 'no app navigation before sign-in');
  await user.click(screen.getByRole('link', { name: 'Inloggen' }));
  await screen.findByRole('heading', { name: 'Welkom terug' });
  assert.equal(window.location.pathname, '/inloggen', 'log-in is a page of its own');
  assert.equal(screen.queryByRole('dialog'), null);
  assert.equal(screen.getByRole('link', { name: 'Vergeten?' }).getAttribute('href'), '/wachtwoord-vergeten');
  await user.click(screen.getByRole('button', { name: 'Inloggen' }));
  await screen.findByText('Vul je e-mail en wachtwoord in.');
  await user.type(screen.getByLabelText('E-mail'), 'karsten');
  await user.type(screen.getByLabelText('Wachtwoord'), 'wrong password!!{Enter}');
  await screen.findByText('Dit e-mailadres of wachtwoord klopt niet.');
  await user.clear(screen.getByLabelText('Wachtwoord'));
  await user.type(screen.getByLabelText('Wachtwoord'), 'correct horse battery{Enter}');
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  assert.equal(window.location.pathname, '/');
  assert.equal(screen.queryByLabelText('Wachtwoord'), null);
  assert.ok(screen.getByText('Beheerder'), 'an admin sees their role');
  assert.ok(screen.getByRole('button', { name: 'Menu, ik@voorbeeld.nl, Beheerder' }), 'the menu button’s name holds what it shows');
  assert.ok(screen.getByRole('button', { name: 'Gebruikers' }), 'an admin manages the accounts');
  await user.click((await appMenu(user)).getByRole('button', { name: 'Uitloggen' }));
  await screen.findByRole('link', { name: 'Inloggen' });
  assert.equal(f.requests.some(r => r.path === '/api/logout' && r.method === 'POST'), true);
});
test('the homepage turns a typed product into a tracked product after sign-up', async () => {
  const f = fixture(); f.control.requireSignIn = true; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  // The search box waits for the session.
  await screen.findByRole('link', { name: 'Inloggen' });
  await user.click((await screen.findAllByRole('button', { name: 'Start met zoeken' }))[0]);
  await screen.findByText('Typ het product dat je zoekt.');
  const field = screen.getByLabelText('Zoek het product dat je goedkoop wilt hebben') as HTMLTextAreaElement;
  const chips = within(screen.getByRole('group', { name: 'Voorbeelden' })).getAllByRole('button').map(chip => chip.textContent ?? '');
  assert.equal(chips.length, 4); assert.equal(new Set(chips).size, 4, 'four different products');
  assert.ok(chips.every(chip => searchIdeas.includes(chip)), 'chips come from the product list');
  assert.ok(searchIdeas.length >= 100 && searchIdeas.every(idea => !/€|\d+\s*euro/i.test(idea)), 'product names only, no prices');
  await waitFor(() => assert.ok(searchIdeas.includes(field.placeholder), `typed out a whole product, got “${field.placeholder}”`), { timeout: 8000, interval: 20 });
  assert.ok(!chips.includes(field.placeholder), 'the typed product is never one of the chips');
  await user.click(screen.getByRole('button', { name: chips[0] }));
  assert.equal(field.value, chips[0]);
  await user.clear(field);
  await user.type(field, 'Mac mini M4 onder €400');
  await user.click(screen.getAllByRole('button', { name: 'Start met zoeken' })[0]);
  await screen.findByRole('heading', { name: 'Wil je MCP gebruiken?' });
  assert.equal(window.location.pathname, '/starten');
  await user.click(screen.getByRole('button', { name: /Nee, ik heb liever geen MCP/ }));
  await screen.findByRole('heading', { name: 'Account maken' });
  assert.ok(screen.getByText('“Mac mini M4 onder €400”'), 'the typed product comes along');
  assert.ok(screen.getByRole('list', { name: 'Stap 2 van 2' }));
  assert.equal(f.requests.some(r => r.path === '/api/track'), false, 'nothing is tracked before sign-up');
  await user.type(screen.getByLabelText('E-mail'), 'ann@example.com');
  await user.type(screen.getByLabelText('Wachtwoord'), 'short{Enter}');
  await screen.findByText('Gebruik een wachtwoord van minimaal 10 tekens.');
  await user.type(screen.getByLabelText('Wachtwoord'), ' but longer{Enter}');
  await screen.findByRole('heading', { name: 'Check je mail' });
  assert.ok(screen.getByText(/We stuurden een code naar ann@example\.com\./));
  assert.equal(f.requests.some(r => r.path === '/api/track'), false, 'nothing is tracked before the code');
  await user.type(screen.getByLabelText('Code'), '123456');
  await screen.findByText(/Je volgt nu “Mac mini M4” tot €\s400/);
  assert.equal(window.location.pathname, '/', 'the dashboard comes next');
  // The product typed before sign-up asks to connect Telegram too; Escape closes it.
  fireEvent(await screen.findByRole('dialog', { name: 'Wil je een bericht bij een deal?' }), new window.Event('cancel', { cancelable: true }));
  await waitFor(() => assert.equal(screen.queryByRole('dialog'), null), { timeout: 3000 });
  assert.deepEqual(f.requests.find(r => r.path === '/api/signup')?.body, { email: 'ann@example.com', password: 'short but longer', prompt: 'Mac mini M4 onder €400', mcp: false });
  assert.deepEqual(f.requests.find(r => r.path === '/api/track')?.body, { prompt: 'Mac mini M4 onder €400' });
  assert.equal(screen.queryByRole('button', { name: 'Gebruikers' }), null, 'the accounts stay with the admins');
  assert.equal(screen.queryByText('Beheerder'), null);
  assert.ok(screen.getByText('ann@example.com'));
  // The add box closes the list on Producten.
  await user.click(screen.getByRole('button', { name: 'Producten', exact: true }));
  await user.type(screen.getByLabelText('Wat wil je hierna goedkoop hebben?'), 'PS5 Slim{Enter}');
  await user.click(await screen.findByRole('button', { name: 'Volg PS5 Slim' }));
  await screen.findByText(/Je volgt nu “PS5 Slim”\./);
}, 15000);
test('choosing MCP signs up and then shows how to connect a client', async () => {
  const f = fixture(); f.control.requireSignIn = true; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await user.click(await screen.findByRole('link', { name: 'Gratis starten' }));
  await screen.findByRole('heading', { name: 'Wil je MCP gebruiken?' });
  await user.keyboard('1');
  await screen.findByRole('heading', { name: 'Account maken' });
  assert.equal(window.location.pathname + window.location.search, '/account-maken?mcp=1');
  assert.ok(screen.getByRole('list', { name: 'Stap 2 van 3' }));
  assert.ok(screen.getByText('Stap 2 van 3', { selector: '.ob-trail-text' }), 'a phone shows the step in words instead of the trail');
  await user.type(screen.getByLabelText('E-mail'), 'ann@example.com');
  await user.type(screen.getByLabelText('Wachtwoord'), 'correct horse battery{Enter}');
  await user.type(await screen.findByLabelText('Code'), '123456');
  await screen.findByRole('heading', { name: 'Koppel MCP' });
  assert.equal(window.location.pathname, '/koppelen');
  assert.equal(screen.getByRole('radio', { name: 'Claude Code' }).getAttribute('aria-checked'), 'true');
  // Claude on claude.ai and ChatGPT take only the URL and sign in on our Toestaan page: no key.
  await user.click(screen.getByRole('radio', { name: 'Claude' }));
  assert.ok(screen.getByText('Claude opent daarna ons inlogscherm. Kies Toestaan, dan ben je gekoppeld. Een sleutel heb je niet nodig.'));
  assert.equal(screen.queryByRole('button', { name: 'Maak je sleutel' }), null);
  assert.ok(screen.getByText('http://localhost:8080/mcp', { selector: 'code' }));
  await user.click(screen.getByRole('radio', { name: 'ChatGPT' }));
  assert.ok(screen.getByText('In ChatGPT zet je eerst Developer mode aan, onder Advanced settings.'));
  await user.click(screen.getByRole('radio', { name: 'Claude Code' }));
  // No line to paste before the key exists; one tap makes it and fills it in.
  assert.equal(screen.queryByRole('button', { name: 'Kopieer' }), null);
  await user.click(screen.getByRole('button', { name: 'Maak je sleutel' }));
  const key = 'mm_' + 'k'.repeat(39) + '0000';
  await screen.findByText('Je sleutel staat in de regel hierboven. Je ziet hem maar één keer.');
  assert.ok(screen.getByText('Dit doe je op je computer.'));
  await user.click(screen.getByRole('button', { name: 'Kopieer' }));
  assert.equal(await window.navigator.clipboard.readText(), `claude mcp add --transport http marktplaats-monitor http://localhost:8080/mcp --header "Authorization: Bearer ${key}"`);
  await screen.findByRole('button', { name: '✓ Gekopieerd' });
  assert.ok(screen.getByRole('heading', { name: /^Klaar:\s*Plak dit in je terminal$/ }), 'copying finishes the step');
  // Codex takes the same key in its config file.
  await user.click(screen.getByRole('radio', { name: 'Codex' }));
  await user.click(screen.getByRole('button', { name: 'Kopieer' }));
  assert.equal(await window.navigator.clipboard.readText(), `[mcp_servers.marktplaats-monitor]\nurl = "http://localhost:8080/mcp"\nhttp_headers = { "Authorization" = "Bearer ${key}" }`);
  // Another client gets the URL and the header in boxes of their own.
  await user.click(screen.getByRole('radio', { name: 'Anders' }));
  const copyButtons = screen.getAllByRole('button', { name: 'Kopieer' });
  assert.equal(copyButtons.length, 2);
  await user.click(copyButtons[1]);
  assert.equal(await window.navigator.clipboard.readText(), `Authorization: Bearer ${key}`);
  // Step 4 turns green on the agent's first request.
  f.control.agentUsed = true;
  await screen.findByRole('heading', { name: /^Klaar:\s*Verbonden$/ }, { timeout: 5000 });
  assert.ok(screen.getByText(/Je agent deed om .* het eerste verzoek\./));
  await user.click(screen.getByRole('link', { name: /Naar het dashboard/ }));
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  assert.equal(window.location.pathname, '/');
});
test('the homepage has a menu, questions and a footer with only real pages', async () => {
  const f = fixture(); f.control.requireSignIn = true; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  const start = await screen.findByRole('link', { name: 'Gratis starten' });
  assert.equal(start.getAttribute('href'), '/starten');
  assert.equal(within(screen.getByRole('navigation', { name: 'Menu' })).getByRole('link', { name: 'Hoe het werkt' }).getAttribute('href'), '/#hoe-het-werkt');
  const footer = document.querySelector('.landing-footer')!;
  const links = Array.from(footer.querySelectorAll('nav.footer-col a')).map(link => [link.textContent, link.getAttribute('href')]);
  assert.deepEqual(links, [['Hoe het werkt', '/#hoe-het-werkt'], ['Veelgestelde vragen', '/#veelgestelde-vragen'], ['AI-agents', '/ai-agents'], ['Tips tegen oplichting', '/tips-tegen-oplichting'], ['Contact', '/contact'], ['Privacybeleid', '/privacy'], ['Algemene voorwaarden', '/voorwaarden']]);
  assert.deepEqual(Array.from(footer.querySelectorAll('nav.footer-col')).map(nav => nav.getAttribute('aria-label')), ['Product', 'Hulp', 'Juridisch']);
  for (const gone of ['/updates', '/hulp/meldingen', '/over-ons', '/blog', '/pers', '/cookies', '/disclaimer']) assert.equal(document.querySelector(`a[href="${gone}"]`), null, gone);
  assert.equal(screen.getByRole('link', { name: /Meer tips tegen oplichting/ }).getAttribute('href'), '/tips-tegen-oplichting');
  // The scam section shows the app's own card on a made-up listing. Without
  // motion (as here) it is one card, still: no pile.
  assert.ok(screen.getByRole('img', { name: 'Scamkans 94%, verdacht' }));
  assert.equal(document.querySelectorAll('.scams-card .risk-card').length, 1);
  assert.equal(document.querySelector('.scams-pile')?.children.length, 0);
  assert.match(document.querySelector('.risk-tab')!.textContent!, /^Mac mini M4 · €\s325 · Aardenburg$/);
  assert.equal(screen.queryByText(/Gratis account/), null, 'no note under the search box');
  const how = within(document.getElementById('hoe-het-werkt')!);
  assert.deepEqual(how.getAllByRole('heading', { level: 3 }).map(heading => heading.textContent), ['1Zeg wat je zoekt', '2Onze bot speurt mee', '3Jij krijgt een seintje']);
  assert.equal(document.querySelectorAll('#hoe-het-werkt img').length, 0, 'the demos use a made-up product, not listing photos');
  assert.ok(within(screen.getByRole('list', { name: 'Vragen' })).getByRole('button', { name: 'Wat kost het?' }));
  const toggle = screen.getByRole('button', { name: 'Menu' });
  await user.click(toggle); assert.equal(toggle.getAttribute('aria-expanded'), 'true');
  await user.keyboard('{Escape}'); assert.equal(toggle.getAttribute('aria-expanded'), 'false');
  await user.click(start);
  await screen.findByRole('heading', { name: 'Wil je MCP gebruiken?' });
  window.history.back();
  await screen.findByRole('heading', { name: /Stop met eeuwig zoeken/ });
});
test('the questions answer in the phone, and a message of your own goes out by email', async () => {
  const f = fixture(); f.control.requireSignIn = true; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  const section = within(await screen.findByRole('region', { name: 'Nog vragen?' }));
  const phone = within(section.getByRole('group', { name: 'Gesprek met de bot van Marktplaats Monitor' }));
  const said = () => Array.from(document.querySelectorAll('.faq-msg')).map(line => [line.classList.contains('is-me') ? 'me' : 'bot', line.firstChild?.textContent]);
  // It opens with two questions answered, ticked in the list.
  assert.deepEqual(said().map(([from]) => from), ['me', 'bot', 'me', 'bot']);
  assert.equal(said()[0][1], 'Wat kost het?');
  const list = within(section.getByRole('list', { name: 'Vragen' }));
  assert.equal(list.getByRole('button', { name: 'Hoe krijg ik een melding op mijn telefoon?' }).getAttribute('aria-current'), 'true');
  // No motion here, so the answer comes at once.
  await user.click(list.getByRole('button', { name: 'Zijn jullie van Marktplaats?' }));
  assert.deepEqual(said().slice(-2), [['me', 'Zijn jullie van Marktplaats?'], ['bot', 'Nee. Marktplaats Monitor is een losse dienst en is niet verbonden aan Marktplaats.']]);
  assert.equal(list.getByRole('button', { name: 'Zijn jullie van Marktplaats?' }).getAttribute('aria-current'), 'true');
  assert.equal(phone.queryAllByRole('button').length, 0, 'the questions live in the list only, also on a phone');
  assert.equal(document.querySelector('.faq-compose-field')?.textContent, 'Bericht', 'no motion here, so nothing is typed in the message bar');
  // A question of your own: the server says no first, then it goes.
  await user.click(section.getByRole('button', { name: 'Stuur ons een bericht' }));
  await user.type(section.getByLabelText('Je e-mailadres'), 'ann@example.com');
  await user.type(section.getByLabelText('Je bericht'), 'Werkt het ook voor Tweedehands.be?');
  f.control.contactDown = true;
  await user.click(section.getByRole('button', { name: 'Versturen' }));
  assert.equal((await section.findByRole('alert')).textContent, 'Probeer het over een uur nog eens.');
  f.control.contactDown = false;
  await user.click(section.getByRole('button', { name: 'Versturen' }));
  await section.findByRole('status');
  assert.deepEqual(f.requests.filter(r => r.path === '/api/contact').at(-1), { path: '/api/contact', method: 'POST', body: { email: 'ann@example.com', message: 'Werkt het ook voor Tweedehands.be?', website: '' } });
  assert.deepEqual(said().slice(-2), [['me', 'Werkt het ook voor Tweedehands.be?'], ['bot', 'Ontvangen! We mailen je terug op ann@example.com.']]);
  assert.equal(section.queryByLabelText('Je bericht'), null, 'the form closes');
  await waitFor(() => assert.equal(document.activeElement, section.getByRole('button', { name: 'Nog een bericht sturen' }), 'the focus goes to the button in its place'));
  await user.click(section.getByRole('button', { name: 'Nog een bericht sturen' }));
  assert.equal((section.getByLabelText('Je e-mailadres') as HTMLInputElement).value, 'ann@example.com', 'the address stays');
  await user.click(section.getByRole('button', { name: 'Annuleren' }));
  await waitFor(() => assert.equal(document.activeElement, section.getByRole('button', { name: 'Stuur ons een bericht' })));
});
test('the chat plays by itself while in view, quietly, and stops for good at a tap', async () => {
  // Motion on, and every observed element in view.
  const media = window.matchMedia, observer = (globalThis as { IntersectionObserver?: unknown }).IntersectionObserver;
  window.matchMedia = ((query: string) => ({ matches: false, media: query, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {} })) as unknown as typeof window.matchMedia;
  class InView { constructor(private seen: (entries: { isIntersecting: boolean; intersectionRatio: number }[]) => void) {} observe() { this.seen([{ isIntersecting: true, intersectionRatio: 1 }]); } disconnect() {} unobserve() {} }
  Object.assign(globalThis, { IntersectionObserver: InView });
  try {
    window.history.replaceState(null, '', '/');
    const f = fixture(); const user = userEvent.setup();
    render(<Questions api={f.api} mail />);
    const bar = () => document.querySelector('.faq-compose-text')?.textContent;
    const said = () => Array.from(document.querySelectorAll('.faq-msg.is-me')).map(line => line.firstChild?.textContent);
    assert.equal(document.querySelector('.faq-thread')?.getAttribute('aria-live'), 'off', 'screen readers don’t hear the play');
    // The third question gets typed into the message bar, then sent.
    await waitFor(() => assert.match(bar() ?? '', /^Hoe vaak/), { timeout: 4000, interval: 50 });
    await waitFor(() => assert.equal(said().at(-1), 'Hoe vaak zoeken jullie?'), { timeout: 6000, interval: 50 });
    // A tap stops it: the message bar empties, the chat speaks up, and the tapped question is answered.
    await user.click(screen.getByRole('button', { name: 'Zijn jullie van Marktplaats?' }));
    assert.equal(bar(), 'Bericht');
    assert.equal(document.querySelector('.faq-thread')?.getAttribute('aria-live'), 'polite');
    await waitFor(() => assert.equal(document.querySelectorAll('.faq-msg').length, 8), { timeout: 4000, interval: 50 });
    await new Promise(resolve => setTimeout(resolve, 3000));
    assert.equal(said().at(-1), 'Zijn jullie van Marktplaats?', 'nothing plays after the tap');
    assert.equal(bar(), 'Bericht');
  } finally {
    window.matchMedia = media;
    Object.assign(globalThis, { IntersectionObserver: observer });
  }
}, 20000);
test('a long chat keeps its last messages, without an answer at the top', async () => {
  window.history.replaceState(null, '', '/');
  const f = fixture(); const user = userEvent.setup();
  render(<Questions api={f.api} mail />);
  const list = within(screen.getByRole('list', { name: 'Vragen' }));
  for (const name of ['Hoe vaak zoeken jullie?', 'Hoe herkennen jullie oplichting?', 'Is een lage scamkans een garantie?', 'Kopen jullie iets voor mij?', 'Sturen jullie berichten naar verkopers?', 'Zijn jullie van Marktplaats?'])
    await user.click(list.getByRole('button', { name }));
  const lines = Array.from(document.querySelectorAll('.faq-msg'));
  assert.equal(lines.length, 12);
  assert.ok(lines[0].classList.contains('is-me'), 'the chat starts with a question');
  assert.equal(lines.at(-2)?.firstChild?.textContent, 'Zijn jullie van Marktplaats?');
});
test('with email off, the questions point to the contact page instead of a form', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.mail = false;
  render(<App api={f.api} pollInterval={25} />);
  const section = within(await screen.findByRole('region', { name: 'Nog vragen?' }));
  assert.equal(section.getByRole('link', { name: 'Stuur ons een bericht' }).getAttribute('href'), '/contact');
  assert.equal(section.queryByRole('button', { name: 'Stuur ons een bericht' }), null);
});
test('an expired session sends the app back to sign-in', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true;
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  // A 401 for a request sent before this browser got a new session (#17)
  // changes nothing: the session still works.
  await act(async () => { window.dispatchEvent(new window.Event('app:unauthorized')); });
  await act(async () => { await new Promise(resolve => setTimeout(resolve, 50)); });
  assert.equal(screen.queryByRole('heading', { name: 'Welkom terug' }), null);
  f.control.signedIn = false;
  await act(async () => { window.dispatchEvent(new window.Event('app:unauthorized')); });
  await screen.findByRole('heading', { name: 'Welkom terug' });
  assert.ok(screen.getByText(/Je sessie is verlopen/));
});
test('a role changed on the server shows when the user comes back to the tab', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; f.control.role = 'user'; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  assert.equal(screen.queryByRole('button', { name: 'Gebruikers' }), null);
  f.control.role = 'admin';
  await act(async () => { window.dispatchEvent(new window.Event('focus')); });
  await user.click(await screen.findByRole('button', { name: 'Gebruikers' }));
  assert.ok(screen.getByText('Beheerder'));
  f.control.role = 'user';
  await act(async () => { window.dispatchEvent(new window.Event('focus')); });
  await waitFor(() => assert.equal(screen.queryByRole('button', { name: 'Gebruikers' }), null));
  assert.equal(screen.queryByText('Beheerder'), null);
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
});
test('returning from Marktplaats shows the outcome and cleans the URL', async () => {
  window.history.replaceState(null, '', '/?account=connected');
  try {
    render(<App api={fixture().api} pollInterval={25} />);
    // Its own page opens, under Profiel.
    await screen.findByRole('heading', { level: 2, name: 'Marktplaats' });
    assert.ok(screen.getByText('Je Marktplaats-account is gekoppeld.'));
    assert.ok(await screen.findByRole('region', { name: 'Marktplaats-account en berichten' }), 'with the account and its drafts');
    assert.ok(screen.getByRole('button', { name: /Terug naar je profiel/ }));
    assert.equal(window.location.search, '');
  } finally { window.history.replaceState(null, '', '/'); }
});
test('message history preserves loaded drafts when refresh fails', async () => {
  const user = userEvent.setup({document}); let fail = false;
  const api: API = async <T,>(path: string) => {
    if (fail) throw new Error('Connection lost. Retry.');
    if (path === '/api/marktplaats/account') return {configured:false,connected:false,name:'',status:'not_connected',reason:''} as T;
    return {paused:false,items:[{id:1,title:'Saved draft',url:'https://www.marktplaats.nl/v/games/m1',body:'Hello',state:'expired',reason:'',created_ms:1,expires_ms:2}]} as T;
  };
  render(<Messaging api={api} />); await screen.findByText('Saved draft'); fail = true;
  await user.click(screen.getByRole('button',{name:'Berichten vernieuwen'}));
  await screen.findByRole('alert'); assert.ok(screen.getByText('Saved draft'));
});
const seed: Config = await Bun.file(new URL('../../config/config.json', import.meta.url)).json();
function config(): Config {
  const result = structuredClone(seed);
  result.search.query = 'PS5'; result.monitor.enabled = false; result.notifications.enabled = false;
  return result;
}
function fixture() {
  const base = config();
  const telegram: TelegramInfo = { ready: false, token_configured: false, token_state: 'none', bot: '', linked_chats: 0, blocked_chats: 0 };
  const status: RuntimeView = { state: 'paused', monitor_enabled: false, notifications_enabled: false, busy: false, revision: 1, products: 3, sent_alerts: 0, pending_alerts: 0, next_poll_ms: 0, last_success_ms: 0, blocked_reason: '', last_error: '', last_action_error: '', last_result: null };
  const data: DashboardView = { watches: [{ id: 'default', config: base, revision: 1, telegram, status }], defaults: base, telegram, shared: { next_request_ms: 0, blocked_reason: '', last_error: '', gap_seconds: 60 }, limit: null };
  const requests: { path: string; method: string; body: any }[] = [];
  const archived = new Map<string, Watch>();
  const control = { offline: false, failWrite: false, failDeals: false, requireSignIn: false, signedIn: false, role: 'admin', linkError: '', blockOnTest: false, codeMs: 600000, serverBehindMs: 0, savedBot: 'MonitorBot', refuseToken: false, resetToken: 'ab'.repeat(32), deleted: false, otherSessions: 2, pending: null as null | { email: string; expires_at: string }, emailToken: 'cd'.repeat(32), undoToken: 'ef'.repeat(32), email: 'ik@voorbeeld.nl', keptArchived: 0, restoreExpired: false, linkDown: false, telegramDown: false,
    pendingSignup: null as null | { email: string; prompt: string; mcp: boolean; password: string }, signupDone: false, signupToken: '12'.repeat(32), sameBrowser: true, linkPrompt: '',
    blocked: false, resetRecent: false, contactDown: false,
    // The keys of AI agents (#33), and whether an agent used the newest one.
    agentKeys: [] as { id: string; hint: string; created_at: string; last_used_at: string | null }[], agentUsed: false,
    // Apps that signed in with OAuth, and whether the app on /oauth/authorize is one the server knows.
    agentApps: [] as { id: string; name: string; redirect_host: string; created_at: string; last_used_at: string | null }[], oauthUnknown: false, oauthMistake: false, consentName: 'Claude', consentHost: 'claude.ai',
    // Whether this session proved it's the owner lately (#107): a sign-in did. The emailed code is reauthCode.
    reauthFresh: true, reauthCode: '482913',
    // A browser clock that runs behind: the window looks open here while the server says it ran out.
    reauthClockBehind: false, reauthDown: false,
    // A code sign-in (#33): the code the mail would have, and whether the account has a password.
    signInCode: '482913', passwordSet: true,
    // Alerts by email (#33).
    alertEmail: false,
    // MAIL_ENABLED: /api/session says it, sign-up signs in at once without it, and the routes that send email refuse.
    mail: true,
    // The model of the AI check in /api/session; undefined like an older server.
    aiModel: undefined as string | undefined };
  // The Gebruikers page (admins only): the accounts, newest first, and the
  // sign-ups that wait for their code. ik@voorbeeld.nl is the admin who asks.
  const now = Date.now(), hour = 3600000, day = 24 * hour;
  const person = (id: string, email: string, patch: Partial<AdminAccount> = {}): AdminAccount => ({ id, email, role: 'user', language: 'nl', you: false, created_ms: now - 20 * day, last_sign_in_ms: now - 3 * hour,
    products: 1, active_products: 1, sessions: 1, blocked_ms: null, deleted_ms: null, pending_email: null, ...patch });
  const admin = {
    people: [
      person('u5', 'nieuw@voorbeeld.nl', { created_ms: now - hour, last_sign_in_ms: null, products: 0, active_products: 0, sessions: 0, pending_email: 'ander@voorbeeld.nl' }),
      person('u4', 'lisa@voorbeeld.nl', { blocked_ms: new Date(2026, 10, 10, 12).getTime(), active_products: 0, sessions: 0 }),
      person('u3', 'tim@voorbeeld.nl', { deleted_ms: new Date(2026, 10, 9, 12).getTime(), products: 0, active_products: 0, sessions: 0 }),
      person('u2', 'anna@voorbeeld.nl', { products: 3, active_products: 2, sessions: 2 }),
      person('u1', 'kees@voorbeeld.nl', { role: 'admin', created_ms: now - 30 * day }),
      person('u0', 'ik@voorbeeld.nl', { role: 'admin', you: true, created_ms: new Date(2026, 10, 2, 9).getTime(), last_sign_in_ms: now - 60000 }),
    ],
    waiting: [{ email: 'bram@voorbeeld.nl', started_ms: now - 20 * 60000, expires_ms: now + 40 * 60000 }, { email: 'anouk@voorbeeld.nl', started_ms: now - 50 * 60000, expires_ms: now + 10 * 60000 }],
    // Scrapers: seven products that are on, so the first scraper is full and the second has two; the third stands by.
    scrapers: {
      scrapers: [
        { id: 'scraper-1', state: 'searching', query: 'PS5 Slim', products: 5, next_request_ms: now + 30000, last_seen_ms: now, reason: '' },
        { id: 'scraper-2', state: 'working', query: '', products: 2, next_request_ms: now + 50000, last_seen_ms: now, reason: '' },
        { id: 'scraper-3', state: 'standby', query: '', products: 0, next_request_ms: 0, last_seen_ms: now, reason: '' },
      ],
      working: 2, products: 7, capacity: 15, per_scraper: 5, check_seconds: 300, interval_seconds: 300, searches_day: 412, more_searches: 0,
      searches: [
        { query: 'PS5 Slim', email: 'anna@voorbeeld.nl', price_check: false, state: 'now', scraper: 'scraper-1', next_ms: 0 },
        { query: 'Lego 10497', email: 'kees@voorbeeld.nl', price_check: true, state: 'queued', scraper: '', next_ms: 0 },
        { query: 'iPhone 13', email: 'anna@voorbeeld.nl', price_check: false, state: 'due', scraper: '', next_ms: now + 3 * 60000 },
        { query: 'Dyson V15', email: 'lisa@voorbeeld.nl', price_check: false, state: 'paused', scraper: '', next_ms: 0 },
      ],
    } as AdminScrapersView,
  };
  const link: TelegramLink = { state: 'none', first_name: '', bot: 'MonitorBot' };
  // What the server does when a chat links, unlinks or blocks the bot.
  const setChat = (state: TelegramLink['state'], name = '') => {
    Object.assign(link, { state, first_name: state === 'none' ? '' : name });
    data.telegram = { ...data.telegram, ready: state === 'linked' };
    for (const watch of data.watches) {
      const on = state === 'linked' ? watch.config.notifications.enabled || watch.config.notifications.max_price_eur !== null : false;
      if (on === watch.config.notifications.enabled) continue;
      watch.config.notifications.enabled = on; watch.revision++; watch.status.revision = watch.revision;
    }
  };
  const account = () => ({ email: control.email, role: control.role });
  // A normal account follows one product (#15); replace swaps one out.
  const limitReached = () => control.role !== 'admin' && data.watches.length >= 1;
  const limitError = () => new APIError('Met een gewoon account volg je één product tegelijk. Vervang je huidige product, of archiveer het eerst.', 409,
    { code: 'watch.account_limit', limit: 1, current: { id: data.watches[0].id, query: data.watches[0].config.search.query, revision: data.watches[0].revision } });
  const replaceWatch = (replace: { id: string; revision: number }) => {
    const old = data.watches.find(w => w.id === replace.id);
    assert.ok(old, 'the replaced product exists');
    assert.equal(replace.revision, old.revision, 'a swap names the current revision');
    old.revision++; old.config.monitor.enabled = false; archived.set(old.id, old); data.watches = data.watches.filter(w => w.id !== old.id);
  };
  const ai: AIStatus = { available: true, key: 'none', key_hint: '', model: 'gpt-6-luna', default_model: 'gpt-6-luna', priced: true, budget_micro_usd: 1_150_000,
    calls_today: 0, spent_today_micro_usd: 0, calls_month: 0, spent_month_micro_usd: 0, last_check_ms: 0, paused_until_ms: 0, pause_reason: '', last_error: '' };
  const deals: DealsView = { items: [], total: 0, saved: 0, review: 0, offset: 0, has_more: false, truncated: false, assessed_ms: Date.now() };
  // GET /api/week: nothing this week, unless a test fills it in.
  const week: WeekView = { days: 7, found: 0, price_drops: 0, scam_hidden: 0, events: [] };
  // The Koopregels per product and the account's; refuse is the next PUT's answer, gone an archived product.
  const buy = { rules: new Map<string, { rules: BuyRules; revision: number }>(), account: { settings: buyerDefaults(), revision: 0 }, refuse: null as APIError | null, gone: false };
  const api: API = async <T,>(path: string, method = 'GET', body?: any): Promise<T> => {
    requests.push({ path, method, body: structuredClone(body) });
    if (control.offline) throw new Error('Disconnected');
    if (control.failWrite && method === 'PUT') throw new Error('settings changed in another tab; reload saved settings before trying again');
    let result: unknown;
    // With email off, a route that would send one says so in the page's language.
    const noMail = () => { if (!control.mail) throw new APIError(window.location.pathname.startsWith('/en/') ? 'The server sends no email yet.' : 'De server stuurt nog geen e-mail.', 503, { code: 'mail.off' }); };
    if (path === '/api/session') { const authenticated = !control.requireSignIn || control.signedIn; result = { required: control.requireSignIn, authenticated, account: authenticated ? account() : null, mail: control.mail, ...(control.aiModel && { ai_model: control.aiModel }) }; }
    // Like the server, errors come in the page's language and a new account gets the page's language.
    else if (path === '/api/login') {
      if (body.password !== 'correct horse battery') throw new Error(window.location.pathname.startsWith('/en/') ? 'This email or password is incorrect.' : 'Dit e-mailadres of wachtwoord klopt niet.');
      // A deleted account (#17): the right password learns it, and may restore it.
      // A blocked account: the server says so in its own words (Gebruikers).
      if (control.blocked) throw new APIError('Dit account is geblokkeerd. Denk je dat dit niet klopt? Neem contact met ons op.', 403, { code: 'account.blocked' });
      if (control.deleted && !body.restore) throw new APIError('Je account is verwijderd.', 409, { code: 'account.deleted', deleted_at: '2026-11-02T20:40:00Z', restorable: !control.restoreExpired });
      if (control.deleted && control.restoreExpired) throw new APIError('Herstellen kan niet meer.', 409, { code: 'account.restore_expired' });
      const restored = control.deleted ? { products: control.keptArchived ? 0 : 1, kept_archived: control.keptArchived } : undefined;
      control.deleted = false; control.signedIn = true; result = { required: true, authenticated: true, account: account(), restored };
    }
    // The account page (#17). The right password is the sign-in one.
    else if (path === '/api/account' && method === 'GET') result = { email: 'ik@voorbeeld.nl', role: control.role, created_at: '2026-11-02T09:00:00Z', other_sessions: control.otherSessions, pending_email: control.pending, password_set: control.passwordSet };
    else if (path === '/api/account/alerts') { if (method === 'POST') control.alertEmail = body.email; result = { email: control.alertEmail, telegram: false, mail: control.mail }; }
    else if (path === '/api/account/password/first') {
      if (!control.reauthFresh) throw new APIError('Bevestig eerst dat jij het bent.', 403, { code: 'account.reauth_needed' });
      control.passwordSet = true; result = { password_set: true };
    }
    else if (path === '/api/account/reauth/code') result = {};
    else if (path === '/api/account/reauth') {
      if (method === 'GET' && control.reauthDown) throw new Error('Disconnected');
      if (method === 'POST') {
        if (body.password !== undefined && body.password !== 'correct horse battery') throw new APIError('Dit wachtwoord klopt niet.', 403, { code: 'account.wrong_password' });
        if (body.code !== undefined && body.code !== control.reauthCode) throw new APIError('Deze code klopt niet. Nog 4 pogingen.', 400, { code: 'signup.code_wrong', tries_left: 4 });
        control.reauthFresh = true;
      }
      result = { fresh_until: control.reauthFresh || control.reauthClockBehind ? new Date(Date.now() + 600000).toISOString() : null, password: control.passwordSet, email: control.email, mail: control.mail };
    }
    else if (path === '/api/code/start') { noMail(); assert.equal(body.accepted_terms, true); result = { email: body.email }; }
    else if (path === '/api/code/verify') {
      if (body.code !== control.signInCode) throw new APIError('Deze code klopt niet. Nog 4 pogingen.', 400, { code: 'signup.code_wrong', tries_left: 4 });
      control.signedIn = true; control.email = body.email; result = { required: true, authenticated: true, account: account() };
    }
    else if (path === '/api/account/mcp-keys' && method === 'GET') {
      if (control.agentUsed && control.agentKeys[0]) control.agentKeys[0].last_used_at = '2026-11-15T20:40:00Z';
      result = { keys: control.agentKeys.map(key => ({ ...key })), max: 5 };
    }
    else if (path === '/api/account/mcp-keys' && method === 'POST') {
      if (!control.reauthFresh) throw new APIError('Bevestig eerst dat jij het bent.', 403, { code: 'account.reauth_needed' });
      if (control.agentKeys.length >= 5) throw new APIError('Je hebt al 5 sleutels. Trek er eerst een in.', 409, { code: 'mcp.key_limit' });
      const key = 'mm_' + 'k'.repeat(39) + String(control.agentKeys.length).padStart(4, '0');
      const row = { id: 'key-' + control.agentKeys.length, hint: key.slice(-4), created_at: '2026-11-15T20:30:00Z', last_used_at: null };
      control.agentKeys.unshift(row); result = { ...row, key };
    }
    else if (path.startsWith('/api/account/mcp-keys/') && path.endsWith('/revoke')) {
      const id = path.split('/')[4];
      if (!control.agentKeys.some(key => key.id === id)) throw new APIError('Deze sleutel bestaat niet meer.', 404, { code: 'mcp.key_not_found' });
      control.agentKeys = control.agentKeys.filter(key => key.id !== id); result = { status: 'revoked' };
    }
    else if (path === '/api/account/oauth-grants') result = { grants: control.agentApps.map(app => ({ ...app })) };
    else if (path.startsWith('/api/account/oauth-grants/') && path.endsWith('/revoke')) {
      const id = path.split('/')[4];
      control.agentApps = control.agentApps.filter(app => app.id !== id); result = { status: 'revoked' };
    }
    else if (path.startsWith('/api/oauth/authorize') && method === 'GET') {
      if (control.oauthUnknown) throw new APIError('Deze app kennen we niet. Begin opnieuw in de app die je wilt koppelen.', 400, { code: 'oauth.client_unknown' });
      if (control.oauthMistake) result = { error_redirect: 'https://claude.ai/api/mcp/auth_callback?error=invalid_request&state=s3', client_name: 'Claude', redirect_host: 'claude.ai' };
      else result = { client_name: control.consentName, redirect_host: control.consentHost, email: control.email };
    }
    else if (path === '/api/oauth/authorize') {
      if (body.allow && !control.reauthFresh) throw new APIError('Bevestig eerst dat jij het bent.', 403, { code: 'account.reauth_needed' });
      const state = new URLSearchParams(body.query).get('state');
      result = { redirect: `https://claude.ai/api/mcp/auth_callback?${body.allow ? 'code=c0de' : 'error=access_denied'}&state=${state}&iss=http%3A%2F%2Flocalhost%3A8080` };
    }
    // The Koopregels (#76): admins only, like the server, with its revisions and the spend cap rule.
    else if (path === '/api/account/buyer' || /^\/api\/watches\/[^/]+\/buy-rules$/.test(path)) {
      if (control.role !== 'admin') throw new APIError('Alleen een beheerder ziet dit.', 403, { code: 'web.admin_only' });
      const capped = (a: BuyerAccount) => a.spend_cap_day_cents !== null || a.spend_cap_week_cents !== null;
      if (path === '/api/account/buyer') {
        if (method === 'PUT') {
          if (body.revision !== buy.account.revision) throw new APIError('Deze koopregels zijn net ergens anders opgeslagen. Bekijk ze opnieuw.', 409, { code: 'buy.conflict' });
          const paying = data.watches.filter(w => buy.rules.get(w.id)?.rules.pay_without_yes).map(w => w.config.search.query);
          if (!capped(body.settings) && paying.length) throw new APIError(`Deze producten betalen zonder ja, dus de bestedingslimiet blijft nodig: ${paying.join(', ')}.`, 400, { code: 'buy.cap_in_use' });
          buy.account = { settings: structuredClone(body.settings), revision: buy.account.revision + 1 };
        }
        result = { ...buy.account, defaults: buyerDefaults() };
      } else {
        const id = path.split('/')[3];
        if (!data.watches.some(w => w.id === id) || buy.gone) throw new APIError('Dit product bestaat niet (meer).', 404, { code: 'watch.not_found' });
        const saved = buy.rules.get(id) ?? { rules: buyDefaults(), revision: 1 };
        if (method === 'PUT') {
          if (buy.refuse) { const refusal = buy.refuse; buy.refuse = null; throw refusal; }
          if (body.revision !== saved.revision) throw new APIError('Deze koopregels zijn net ergens anders opgeslagen. Bekijk ze opnieuw.', 409, { code: 'buy.conflict' });
          assert.deepEqual(Object.keys(body.rules).sort(), Object.keys(buyDefaults()).sort(), 'the page sends the whole rules');
          if (body.rules.pay_without_yes && !capped(buy.account.settings)) throw new APIError('Betalen zonder ja kan alleen met een bestedingslimiet per dag of per week.', 400, { code: 'buy.pay_needs_cap' });
          buy.rules.set(id, { rules: structuredClone(body.rules), revision: saved.revision + 1 });
        }
        result = { ...(buy.rules.get(id) ?? saved), defaults: buyDefaults() };
      }
    }
    else if (path.startsWith('/api/account/') && !path.startsWith('/api/account/telegram')) {
      const wrong = () => { throw new APIError('Dit wachtwoord klopt niet.', 403, { code: 'account.wrong_password' }); };
      if (path === '/api/account/password') { if (body.current !== 'correct horse battery') wrong(); control.otherSessions = 0; result = { other_sessions: 0 }; }
      else if (path === '/api/account/sessions/end-others') { control.otherSessions = 0; result = { other_sessions: 0 }; }
      else if (path === '/api/account/email') { noMail(); if (body.password !== 'correct horse battery') wrong(); control.pending = { email: body.email, expires_at: new Date(Date.now() + 86400000).toISOString() }; result = { pending_email: control.pending }; }
      else if (path === '/api/account/email/resend') { noMail(); result = { pending_email: control.pending }; }
      else if (path === '/api/account/email/cancel') { control.pending = null; result = { pending_email: null }; }
      else if (path === '/api/account/delete') { if (body.password !== 'correct horse battery') wrong(); control.deleted = true; control.signedIn = false; result = { email: 'ik@voorbeeld.nl' }; }
    }
    // Gebruikers: the server refuses in this order, and answers with the account as it is now.
    else if (path === '/api/admin/accounts') {
      if (control.role !== 'admin') throw new APIError('Alleen een beheerder ziet dit.', 403, { code: 'web.admin_only' });
      result = { accounts: admin.people, pending_signups: admin.waiting };
    }
    else if (path === '/api/admin/scrapers') {
      if (control.role !== 'admin') throw new APIError('Alleen een beheerder ziet dit.', 403, { code: 'web.admin_only' });
      result = admin.scrapers;
    }
    else if (path.startsWith('/api/admin/accounts/')) {
      const [, , , , id, action] = path.split('/');
      const target = admin.people.find(item => item.id === id);
      const refuse = (text: string, status: number, code: string) => { throw new APIError(text, status, { code }); };
      if (!target) refuse('Dit account bestaat niet (meer).', 404, 'admin.not_found');
      const account = target!;
      if (account.you) refuse('Dat doe je voor je eigen account op je accountpagina.', 403, 'admin.self');
      if (action !== 'unblock' && action !== 'sign-out' && account.role === 'admin') refuse('Maak dit account eerst weer gewone gebruiker met remove-admin op de server.', 403, 'admin.target_admin');
      if (action !== 'unblock' && account.deleted_ms !== null) refuse('Dit account is verwijderd. Het komt pas terug als de eigenaar weer inlogt.', 409, 'admin.target_deleted');
      if (action === 'reset' && account.blocked_ms !== null) refuse('Dit account is geblokkeerd. Deblokkeer het eerst.', 409, 'admin.target_blocked');
      if (action === 'reset' && control.resetRecent) refuse('Dit account kreeg het afgelopen uur al 3 resetlinks. Probeer het later opnieuw.', 409, 'admin.reset_recent');
      if (action === 'reset') noMail();
      // The admin's own password.
      if (action === 'delete' && body.password !== 'correct horse battery') refuse('Dit wachtwoord klopt niet.', 403, 'account.wrong_password');
      if (action === 'sign-out') account.sessions = 0;
      else if (action === 'block') Object.assign(account, { blocked_ms: Date.now(), sessions: 0 });
      else if (action === 'unblock') account.blocked_ms = null;
      else if (action === 'delete') Object.assign(account, { deleted_ms: Date.now(), sessions: 0, products: 0, active_products: 0 });
      else assert.equal(action, 'reset', `Unknown admin action ${action}`);
      result = { account };
    }
    else if (path.startsWith('/api/email-change/')) {
      const undo = path.includes('/undo');
      if (body.token !== (undo ? control.undoToken : control.emailToken)) throw new APIError(undo ? 'Deze link werkt niet meer. Een link om terug te zetten werkt 7 dagen en één keer.' : 'Deze link werkt niet meer. Vraag op je accountpagina een nieuwe aan.', 410, { code: 'account.email_link_invalid' });
      if (path === '/api/email-change/check') result = { from: 'ik@voorbeeld.nl', to: 'nieuw@voorbeeld.nl', created_at: '2026-11-02T20:40:00Z' };
      else if (control.linkDown) throw new APIError('Er ging iets mis. Probeer het opnieuw.', 503);
      else if (path === '/api/email-change/confirm') { control.emailToken = ''; control.email = 'nieuw@voorbeeld.nl'; result = { email: 'nieuw@voorbeeld.nl' }; }
      else if (path === '/api/email-change/undo/check') result = { from: 'nieuw@voorbeeld.nl', to: 'ik@voorbeeld.nl', created_at: '2026-11-02T20:40:00Z' };
      else { control.undoToken = ''; control.signedIn = false; result = { email: 'ik@voorbeeld.nl', reset_token: control.resetToken }; }
    }
    else if (path === '/api/logout') { control.signedIn = false; result = { required: true, authenticated: false }; }
    // Password reset (#16): only control.resetToken works, once; using it signs the account out.
    else if (path === '/api/password-reset') { noMail(); result = { status: 'sent' }; }
    // A message from the homepage's questions; contactDown is the server refusing it.
    else if (path === '/api/contact') { noMail(); if (control.contactDown) throw new APIError('Probeer het over een uur nog eens.', 429); result = { ok: true }; }
    else if (path.startsWith('/api/password-reset/')) {
      if (!control.resetToken || body.token !== control.resetToken) throw new APIError(window.location.pathname.startsWith('/en/') ? 'This link no longer works. Ask for a new one.' : 'Deze link werkt niet meer. Vraag een nieuwe aan.', 410);
      if (path.endsWith('/confirm')) { control.resetToken = ''; control.signedIn = false; }
      result = { email: 'ik@voorbeeld.nl' };
    }
    // With email off there is no code: the account is made and signed in at
    // once, or refused when the address has one. The answer leaves out mail.
    else if (path === '/api/signup' && !control.mail) {
      if (body.email === control.email) throw new APIError('Er is al een account met dit e-mailadres. Log in.', 409, { code: 'account.exists' });
      control.signedIn = true;
      result = { required: true, authenticated: true, account: { email: body.email, role: 'user', language: window.location.pathname.startsWith('/en/') ? 'en' : 'nl' }, prompt: body.prompt ?? '', mcp: !!body.mcp };
    }
    else if (path === '/api/signup') { control.pendingSignup = { email: body.email, prompt: body.prompt ?? '', mcp: !!body.mcp, password: body.password }; result = { email: body.email }; }
    else if (path.startsWith('/api/signup/') && !control.mail) noMail();
    else if (path === '/api/signup/verify' || path === '/api/signup/link/confirm') {
      const pending = control.pendingSignup;
      if (control.signupDone) throw new APIError('Je account is al bevestigd, op een ander apparaat. Log hier in.', 410, { code: 'signup.done' });
      if (path === '/api/signup/verify' && body.code !== '123456') throw new APIError('Deze code klopt niet. Nog 4 pogingen.', 400, { code: 'signup.code_wrong', tries_left: 4 });
      if (path === '/api/signup/link/confirm' && body.token !== control.signupToken) throw new APIError('Deze link werkt niet meer. Een link werkt één uur, en alleen de nieuwste.', 410, { code: 'signup.link_invalid' });
      if (path === '/api/signup/link/confirm' && !control.sameBrowser && body.password !== pending?.password) throw new APIError('Dit wachtwoord klopt niet. Gebruik het wachtwoord dat je bij het aanmelden koos.', 403, { code: 'signup.wrong_password' });
      control.signedIn = true; control.pendingSignup = null;
      result = { required: true, authenticated: true, account: { email: pending?.email ?? 'link@voorbeeld.nl', role: 'user', language: window.location.pathname.startsWith('/en/') ? 'en' : 'nl' }, prompt: pending?.prompt ?? control.linkPrompt, mcp: pending?.mcp ?? false };
    }
    else if (path === '/api/signup/resend') result = { retry_after: 60 };
    else if (path === '/api/signup/link/check') {
      if (body.token !== control.signupToken) throw new APIError('Deze link werkt niet meer. Een link werkt één uur, en alleen de nieuwste.', 410, { code: 'signup.link_invalid' });
      result = { email: control.pendingSignup?.email ?? 'link@voorbeeld.nl', same_browser: control.sameBrowser };
    }
    else if (path === '/api/track') {
      if (body.replace) replaceWatch(body.replace); else if (limitReached()) throw limitError();
      const [, query, price] = /^(.*?)(?: (?:under|onder) €(\d+))?$/.exec(body.prompt)!;
      const config = structuredClone(base); config.search.query = query; config.monitor.enabled = true; config.notifications.max_price_eur = price ? Number(price) : null;
      const watch = { id: 'tracked-' + data.watches.length, config, revision: 2, telegram: data.telegram, status: structuredClone(status) };
      data.watches.push(watch); result = watch;
    }
    else if (path === '/api/price-check') result = { id: 'job', status: 'done', result: { query: body.query, checked_ms: Date.now(), fetched: 12, excluded: 0, groups: [{ label: body.query, outliers: 0, median_cents: 30000, note: '',
      items: [24000, 28000, 34000].map((cents, i) => ({ id: `p${i}`, title: `${body.query} ${i}`, url: `https://www.marktplaats.nl/v/p${i}`, price_cents: cents })),
      common: { label: '', low_cents: 26000, high_cents: 34000, explanation: '' },
      ranges: ([['lowball', 'Bod', 18000, 22500], ['good_deal', 'Goede deal', 22500, 27000], ['fair', 'Eerlijke prijs', 27000, 30000]] as const).map(([kind, label, low_cents, high_cents]) => ({ kind, label, low_cents, high_cents, explanation: '' })) }] } };
    else if (path === '/api/week') result = week;
    else if (path.includes('/deals')) { if (control.failDeals) throw new Error('Disconnected'); result = deals; }
    else if (path === '/api/watches' && method === 'GET') result = { ...data, limit: control.role === 'admin' ? null : 1 };
    else if (path === '/api/watches' && method === 'POST') {
      if (body.replace) replaceWatch(body.replace); else if (limitReached()) throw limitError();
      const watch = { id: 'created', config: body.config, revision: 1, telegram: data.telegram, status: structuredClone(status) };
      data.watches.push(watch); result = watch;
    } else if (path === '/api/telegram/check') {
      if (control.refuseToken) throw new Error('Telegram kent deze bottoken niet. Check hem bij BotFather.');
      result = { bot: control.savedBot };
    } else if (path === '/api/telegram' && method === 'PUT') {
      assert.deepEqual(Object.keys(body), ['token'], 'Admins save a token, and nothing else');
      data.telegram = { ...data.telegram, token_configured: true, token_state: 'saved', bot: control.savedBot }; result = data.telegram;
    }
    else if (path === '/api/account/telegram') { if (control.telegramDown) throw new Error('Disconnected'); result = link; }
    else if (path === '/api/account/telegram/link') {
      if (control.linkError) throw new Error(control.linkError);
      if (!control.reauthFresh) throw new APIError('Bevestig eerst dat jij het bent.', 403, { code: 'account.reauth_needed' });
      result = { url: 'https://t.me/MonitorBot?start=abc', qr: [[true, false], [false, true]], expires_ms: Date.now() - control.serverBehindMs + control.codeMs, ttl_ms: control.codeMs };
    }
    else if (path === '/api/account/telegram/unlink') { setChat('none'); result = { state: 'none' }; }
    else if (path === '/api/account/telegram/test') {
      if (control.blockOnTest) { setChat('blocked', link.first_name); throw new Error('Koppel eerst Telegram.'); }
      result = { status: 'sent' };
    }
    else if (path === '/api/ai' || path.startsWith('/api/ai/')) {
      const action = path.split('/').slice(3).join('/');
      // Like the server: OpenAI refuses a bad key, and only the last 4 characters come back.
      if (action === 'key') {
        const key = String(body.api_key).trim();
        if (key.startsWith('sk-proj-BAD')) throw new APIError('Deze sleutel werkt niet.', 400, { code: 'web.ai_key_invalid' });
        Object.assign(ai, { key: 'saved', key_hint: key.slice(-4) });
      }
      else if (action === 'key/delete') Object.assign(ai, { key: 'none', key_hint: '' });
      else if (action === 'test') result = { status: 'Test alert sent. Check Telegram.' };
      // Like the server: trimmed, a name of letters, digits and . _ : -, with a price, and empty is the default.
      else if (action === 'model') {
        const model = String(body.model).trim();
        if (model && !/^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$/.test(model)) throw new APIError('Vul een modelnaam in van hoogstens 64 tekens: letters, cijfers en . _ : -, te beginnen met een letter of cijfer. Leeg is het standaardmodel.', 400, { code: 'web.ai_model_invalid' });
        if (model === 'gpt-7-pro') throw new APIError('Geen prijs bekend voor gpt-7-pro. Zet hem eerst in AI_PRICES in .env, zodat het dagbudget klopt.', 400, { code: 'web.ai_model_no_price' });
        ai.model = model || ai.default_model;
      }
      result ??= ai;
    }
    else if (path === '/api/resume') { data.shared.blocked_reason = ''; data.watches.forEach(w => w.status.blocked_reason = ''); result = { status: 'cleared' }; }
    else {
      const [, , , id, action] = path.split('/');
      const watch = data.watches.find(w => w.id === id) ?? archived.get(id);
      assert.ok(watch, `Unknown request ${path}`);
      if (method === 'GET') result = watch;
      else if (action === 'archive') { watch.revision++; archived.set(id, watch); data.watches = data.watches.filter(w => w.id !== id); result = { revision: watch.revision }; }
      else if (action === 'restore') { if (body.replace) replaceWatch(body.replace); else if (limitReached()) throw limitError(); watch.revision++; watch.status.revision = watch.revision; data.watches.push(watch); archived.delete(id); result = watch; }
      else if (action === 'check') result = { status: 'queued' };
      else {
        assert.equal(body.revision, watch.revision, 'Writes include the current revision');
        if (action === 'monitor') watch.config.monitor.enabled = body.action === 'start';
        else watch.config = body.config;
        watch.revision++; watch.status.revision = watch.revision;
        watch.status.monitor_enabled = watch.config.monitor.enabled; result = watch;
      }
    }
    // The server sends each watch's state; the tests change the flags, so this follows the server's rule (monitor.watchState).
    for (const w of data.watches) w.status.state = w.status.busy ? (w.status.blocked_reason || data.shared.blocked_reason ? 'stopped' : 'checking') : !w.config.monitor.enabled ? 'paused' : w.status.blocked_reason || data.shared.blocked_reason ? 'stopped' : w.status.next_poll_ms > Date.now() ? 'waiting' : 'queued';
    return structuredClone(result) as T;
  };
  return { api, data, requests, control, deals, week, ai, link, setChat, admin, buy };
}
// The server's defaults (config.DefaultBuyRules, DefaultBuyerAccount).
function buyDefaults(): BuyRules {
  return { version: 1, mode: 'off', price: { opening: 'good_deal', opening_percent: 80, max_cents: null, step_cents: 500 }, bid_listings: { allowed: false, max_cents: null },
    pickup: { allowed: false, max_km: 25 }, shipping: { allowed: false, max_cost_cents: 1000, only_with_buyer_protection: true }, pay_without_yes: false,
    scam: { stop_from: 'possible', stop_percent: null }, negotiations: { max_open: 1, stop_others_on_deal: true }, tone: '' };
}
const buyerDefaults = (): BuyerAccount => ({ version: 1, first_name: '', pickup_times: [], spend_cap_day_cents: null, spend_cap_week_cents: null });
async function setup() {
  const f = fixture(); const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await user.click(await screen.findByRole('button', { name: 'Producten', exact: true }));
  await screen.findByRole('button', { name: 'PS5 bewerken' });
  return { ...f, user };
}

test('draft conversion retains all search, monitoring and notification fields', () => {
  const base = config(); base.search.distance_meters = 1500; base.search.postcode = '1011AB';
	base.search.include_reserved = false;
  base.search.attribute_ids = [12, 34]; base.search.attribute_keys = ['condition:used'];
  base.search.attribute_ranges = ['Size:1:2']; base.search.extra_params = { filter: ['value'] };
  base.search.offered_since = '2026-08-30T10:00:00Z';
	const draft = toDraft(base); assert.equal(draft.distance, '1.5');
	assert.equal(draft['show-reserved'], false);
  const output = fromDraft(base, draft, true);
  assert.equal(output.search.distance_meters, 1500);
  assert.deepEqual(output.search.extra_params, base.search.extra_params);
  assert.equal(new Date(output.search.offered_since).getTime(), new Date(base.search.offered_since).getTime());
  assert.deepEqual(output.monitor, base.monitor);
  assert.deepEqual(output.notifications, { ...base.notifications, include_keywords: base.notifications.include_keywords ?? [], exclude_keywords: base.notifications.exclude_keywords ?? [] });
	assert.equal(fromDraft(base, { ...draft, 'show-reserved': true }, true).search.include_reserved, true);
});
test('validation rejects bad ranges, categories, IDs, JSON and unconfigured alerts', () => {
  const base = config();
  for (const [changes, field] of [
    [{ 'search-min': '20', 'search-max': '10' }, 'search-max'],
    [{ 'parent-category': '', 'child-category': '2954' }, 'parent-category'],
    [{ 'attribute-ids': '1, nope' }, 'attribute-ids'],
    [{ 'extra-params': '{' }, 'extra-params'],
    [{ 'extra-params': '{"x":1}' }, 'extra-params'],
    [{ 'alert-age': '0' }, 'alert-age'],
    [{ query: '   ' }, 'query'],
    [{ postcode: '', distance: '5' }, 'postcode'],
    [{ 'fixed-price': false, 'bid-price': false }, 'fixed-price'],
    [{ 'notifications-enabled': true }, 'notifications-enabled'],
  ] as const) assert.throws(() => fromDraft(base, { ...toDraft(base), ...changes }, false), (error: unknown) => error instanceof FieldError && error.field === field);
});
test('API carries CSRF tokens, JSON bodies and useful server errors', async () => {
  const original = globalThis.fetch;
  const calls: RequestInit[] = [];
  globalThis.fetch = async (_url, init) => { calls.push(init!); return calls.length === 1 ? new Response('{}', { headers: { 'X-CSRF-Token': 'test-csrf' } }) : new Response('{"error":"revision conflict"}', { status: 409 }); };
  try {
    const api = createAPI(); await api('/api/watches');
    await assert.rejects(api('/api/watches/default', 'PUT', { revision: 3 }), /revision conflict/);
    assert.equal((calls[1].headers as Record<string, string>)['X-CSRF-Token'], 'test-csrf');
    assert.equal(calls[1].body, '{"revision":3}');
  } finally { globalThis.fetch = original; }
});
test('a normal account at its limit swaps its product, and Ongedaan maken swaps back', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; f.control.role = 'user'; const user = userEvent.setup();
  f.data.watches[0].config.monitor.enabled = true; f.data.watches[0].config.notifications.max_price_eur = 300;
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  // Producten says the limit, its add box says what a new product replaces,
  // and the sidebar's button opens the swap.
  await user.click(screen.getByRole('button', { name: 'Producten', exact: true }));
  await screen.findByText('Met een gewoon account volg je één product tegelijk.');
  assert.ok(screen.getByText('1 actief · 1 van 1 product'));
  assert.ok(screen.getByText('Je volgt één product tegelijk. Een nieuw product vervangt PS5.'));
  assert.ok(screen.getByText('We checken de producten van iedereen om de beurt, dus een check kan iets later komen dan ingesteld.'));
  await user.click(screen.getByRole('button', { name: 'Ander product volgen' }));
  assert.ok(await screen.findByText(/^Dit vervangt “PS5” \(tot €\s300\)\. Je kunt dat daarna ongedaan maken\.$/));
  await user.type(screen.getByLabelText('Product en eventueel je maximumprijs'), 'Steam Deck onder €250{Enter}');
  await screen.findByText(/€\s260 – €\s340/);
  await user.click(screen.getByRole('button', { name: 'Vervang PS5' }));
  await screen.findByText(/^Je volgt nu “Steam Deck” tot €\s250\. “PS5” is gestopt\.$/);
  assert.deepEqual(f.requests.find(r => r.method === 'POST' && r.path === '/api/watches')?.body.replace, { id: 'default', revision: 1 });
  await user.click(screen.getByRole('button', { name: 'Producten', exact: true }));
  assert.ok(await screen.findByText('Je volgt één product tegelijk. Een nieuw product vervangt Steam Deck.'));
  // Undo: PS5 comes back and starts again, Steam Deck stops.
  await user.click(screen.getByRole('button', { name: 'Ongedaan maken' }));
  await screen.findByText('Je volgt weer “PS5”.');
  assert.deepEqual(f.requests.find(r => r.path === '/api/watches/default/restore')?.body, { revision: 2, replace: { id: 'created', revision: 2 } });
  assert.equal(f.requests.filter(r => r.path === '/api/watches/default/monitor').at(-1)?.body.action, 'start', 'it was active, so it starts again');
  assert.equal(screen.queryByRole('button', { name: 'Ongedaan maken' }), null);
  await screen.findByRole('article', { name: 'PS5' });
  assert.deepEqual(f.data.watches.map(w => w.id), ['default']);
});
test('a product typed before signing in, at the limit, opens Product toevoegen and replaces nothing', async () => {
  window.history.replaceState(null, '', '/inloggen?zoek=' + encodeURIComponent('Steam Deck onder €300'));
  const f = fixture(); f.control.requireSignIn = true; f.control.role = 'user'; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { name: 'Welkom terug' });
  await user.type(screen.getByLabelText('E-mail'), 'ik@voorbeeld.nl');
  await user.type(screen.getByLabelText('Wachtwoord'), 'correct horse battery{Enter}');
  await screen.findByText(/^Dit vervangt “PS5”\./);
  assert.equal((screen.getByLabelText('Product en eventueel je maximumprijs') as HTMLInputElement).value, 'Steam Deck onder €300');
  assert.ok(await screen.findByRole('button', { name: 'Vervang PS5' }));
  assert.equal(f.requests.filter(r => r.path === '/api/track').length, 1);
  assert.equal(f.requests.filter(r => r.method === 'POST' && r.path === '/api/watches').length, 0, 'nothing is replaced without a click');
  assert.equal(screen.queryByRole('alert', { name: /één product/ }), null, 'no error, but the page');
});
test('adds a product from one search box, shows the usual price and starts it straight away', async () => {
  const { user, requests, data } = await setup();
  await user.click(screen.getByRole('button', { name: 'Product toevoegen' }));
  await user.type(screen.getByLabelText('Product en eventueel je maximumprijs'), 'Steam Deck onder €300{Enter}');
  await screen.findByText(/€\s260 – €\s340/);
  assert.deepEqual(requests.find(r => r.path === '/api/price-check')?.body, { query: 'Steam Deck' });
  assert.equal((screen.getByLabelText('Maximumprijs (€)') as HTMLInputElement).value, '300');
  assert.ok(screen.getByText('2 advertenties'));
  const slider = screen.getByRole('slider', { name: 'Je max op de liniaal' });
  assert.match(slider.getAttribute('aria-valuetext')!, /^Jouw max €\s300$/);
  assert.equal(document.querySelector('.ruler-zone.is-good')?.textContent, 'Goede deal');
  await user.click(screen.getByRole('button', { name: /Gebruik €\s270/ }));
  assert.equal((screen.getByLabelText('Maximumprijs (€)') as HTMLInputElement).value, '270');
  assert.equal(slider.getAttribute('aria-valuenow'), '270', 'the eyes follow the field');
  // The arrow keys move the eyes, and the field follows them.
  fireEvent.keyDown(slider, { key: 'ArrowRight' });
  assert.equal((screen.getByLabelText('Maximumprijs (€)') as HTMLInputElement).value, '275');
  fireEvent.keyDown(slider, { key: 'ArrowLeft' });
  assert.equal(requests.filter(r => r.method === 'POST' && r.path === '/api/watches').length, 0);
  await user.click(screen.getByRole('button', { name: /^Volg Steam Deck tot €\s270$/ }));
  await screen.findByText(/Je volgt nu “Steam Deck” tot €\s270/);
  const write = requests.find(r => r.method === 'POST' && r.path === '/api/watches');
  assert.equal(write?.body.config.search.query, 'Steam Deck');
  assert.equal(write?.body.config.notifications.max_price_eur, 270);
  assert.equal(write?.body.config.monitor.enabled, false, 'created paused, as the server requires');
  assert.equal(requests.find(r => r.path === '/api/watches/created/monitor')?.body.action, 'start');
  assert.equal(data.watches.find(w => w.id === 'created')?.config.monitor.enabled, true);
  assert.equal(screen.getByRole('button', { name: 'Dashboard', exact: true }).getAttribute('aria-current'), 'page');
});
test('adding a product validates the area before creating anything', async () => {
  const { user, requests } = await setup();
  await user.click(screen.getByRole('button', { name: 'Product toevoegen' }));
  await user.click(screen.getByRole('button', { name: 'Prijzen opzoeken' }));
  await screen.findByText('Typ het product dat je zoekt.');
  await user.type(screen.getByLabelText('Product en eventueel je maximumprijs'), 'Mac mini{Enter}');
  await user.click(await screen.findByRole('button', { name: /^Waar Heel Nederland/ }));
  assert.equal((document.querySelector('dialog.add-sheet') as HTMLDialogElement).open, true);
  await user.click(screen.getByRole('button', { name: '10 km' }));
  assert.equal((screen.getByLabelText('Afstand (km)') as HTMLInputElement).value, '10');
  await user.click(screen.getByRole('button', { name: 'Klaar' }));
  await user.click(screen.getByRole('button', { name: 'Volg Mac mini' }));
  await screen.findByText(/Vul een geldige postcode in/);
  assert.equal(document.activeElement, screen.getByLabelText('Postcode'));
  assert.equal(requests.filter(r => r.method === 'POST' && r.path === '/api/watches').length, 0);
  await user.type(screen.getByLabelText('Postcode'), '1011AB');
  assert.ok(screen.getByRole('button', { name: /^Waar Binnen 10 km van 1011AB/ }));
  await user.click(screen.getByRole('button', { name: 'Volg Mac mini' }));
  await screen.findByText(/Je volgt nu “Mac mini”\./);
  const config = requests.find(r => r.method === 'POST' && r.path === '/api/watches')?.body.config;
  assert.equal(config.search.postcode, '1011AB'); assert.equal(config.search.distance_meters, 10000);
});
test('adding a product has no how-often choice: every product is checked every 5 minutes', async () => {
  const { user } = await setup();
  await user.click(screen.getByRole('button', { name: 'Product toevoegen' }));
  await user.type(screen.getByLabelText('Product en eventueel je maximumprijs'), 'Steam Deck onder €300{Enter}');
  await screen.findByText(/€\s260 – €\s340/);
  assert.ok(screen.getByRole('button', { name: /^Waar Heel Nederland/ }));
  assert.equal(screen.queryByRole('button', { name: /^Hoe vaak/ }), null);
  assert.equal(screen.queryByRole('radio'), null);
});
test('a product on Producten is one card: tapping it opens the product, the rest is in its ⋯ menu', async () => {
  const { user } = await setup();
  const card = screen.getByRole('article', { name: 'PS5' });
  const menu = card.querySelector('details.watch-menu')!;
  for (const name of ['PS5 volgen', 'PS5 bewerken', 'Nu checken', 'PS5 archiveren'])
    assert.ok(menu.contains(within(card).getByRole(name === 'PS5 volgen' ? 'switch' : 'button', { name })), `${name} is in the menu`);
  assert.equal(card.querySelectorAll(':scope > button, :scope > div button:not(.watch-open)').length, 0, 'no buttons on the card itself');
  await user.click(within(card).getByRole('button', { name: 'PS5' }));
  await screen.findByRole('heading', { level: 2, name: 'PS5' });
  assert.ok(screen.getByRole('button', { name: 'Deals vernieuwen' }), 'the product page lists its deals');
});
test('the editor has no interval field either', async () => {
  const { user } = await setup();
  await user.click(screen.getByRole('button', { name: 'PS5 bewerken' }));
  await user.click(screen.getByRole('tab', { name: 'Volgen' }));
  assert.equal(screen.queryByLabelText(/interval/i), null);
  assert.ok(screen.getByRole('heading', { name: 'Elke 5 minuten' }));
});
test('a new product asks to connect Telegram in a popup, which Niet nu closes', async () => {
  const { user, requests } = await setup();
  await user.click(screen.getByRole('button', { name: 'Product toevoegen' }));
  await user.type(screen.getByLabelText('Product en eventueel je maximumprijs'), 'Steam Deck onder €300{Enter}');
  await screen.findByText(/€\s260 – €\s340/);
  await user.click(screen.getByRole('button', { name: /^Volg Steam Deck tot €\s300$/ }));
  const sheet = await screen.findByRole('dialog', { name: 'Wil je een bericht bij een deal?' });
  assert.equal((sheet as HTMLDialogElement).open, true);
  assert.ok(within(sheet).getByText(/^Scan de code met de camera van je telefoon en tik in Telegram op Start\. Dan krijg je een bericht zodra er een Steam Deck onder €\s300 verschijnt\.$/));
  // On a computer nothing is the one button to press, so the focus starts on the question.
  assert.equal(document.activeElement, within(sheet).getByRole('heading', { name: 'Wil je een bericht bij een deal?' }));
  // What an alert looks like, a little under the max.
  assert.ok(within(sheet).getByText('Zo komt een deal binnen'));
  assert.ok(within(sheet).getByText(/^Steam Deck · €\s279$/));
  // The code is made as the popup opens: there is no Koppel Telegram to press first.
  await within(sheet).findByRole('img', { name: 'QR-code die Telegram opent' });
  assert.equal(requests.filter(r => r.method === 'POST' && r.path === '/api/account/telegram/link').length, 1);
  // While it asks, the dashboard's own nudge waits.
  assert.equal(screen.queryByText(/^Mis geen deal/), null);
  await user.click(within(sheet).getByRole('button', { name: 'Niet nu' }));
  await waitFor(() => assert.equal(screen.queryByRole('dialog', { name: 'Wil je een bericht bij een deal?' }), null));
  assert.equal(screen.queryByText(/^Mis geen deal/), null, 'Niet nu counts as Later');
});
test('the popup after a new product offers the code and Telegram Desktop, and turns into linked', async () => {
  const f = fixture(), user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await user.click(await screen.findByRole('button', { name: 'Producten', exact: true }));
  await user.type(screen.getByLabelText('Wat wil je hierna goedkoop hebben?'), 'Mac mini onder €400{Enter}');
  await user.click(await screen.findByRole('button', { name: /^Volg Mac mini tot €\s400$/ }));
  const sheet = await screen.findByRole('dialog', { name: 'Wil je een bericht bij een deal?' });
  await within(sheet).findByRole('img', { name: 'QR-code die Telegram opent' });
  assert.equal(within(sheet).getByRole('link', { name: 'Open Telegram Desktop' }).getAttribute('href'), 'tg://resolve?domain=MonitorBot&start=abc');
  const web = within(sheet).getByRole('link', { name: 't.me/MonitorBot' });
  assert.equal(web.getAttribute('href'), 'https://t.me/MonitorBot?start=abc');
  assert.equal(web.getAttribute('rel'), 'noopener noreferrer');
  assert.ok(within(sheet).getByText('De code werkt 10 minuten.'));
  assert.ok(within(sheet).getByText('Wacht op Start in Telegram…'));
  act(() => f.setChat('linked', 'Sam'));
  await within(sheet).findByRole('heading', { name: 'Gekoppeld met Telegram · Sam' }, { timeout: 5000 });
  assert.ok(within(sheet).getByText(/^Vanaf nu komt elke Mac mini onder €\s400 binnen in je chat met @MonitorBot\. Er staat al een voorbeeld klaar\.$/));
  await user.click(within(sheet).getByRole('button', { name: 'Klaar' }));
  await waitFor(() => assert.equal(screen.queryByRole('dialog'), null));
}, 15000);
test('a new product without a max asks too, and says the max comes first', async () => {
  const f = fixture(), user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await user.click(await screen.findByRole('button', { name: 'Producten', exact: true }));
  await user.type(screen.getByLabelText('Wat wil je hierna goedkoop hebben?'), 'iPad{Enter}');
  await user.click(await screen.findByRole('button', { name: 'Volg iPad' }));
  const popup = await screen.findByRole('dialog', { name: 'Wil je een bericht bij een deal?' });
  within(popup).getByText('Scan de code met de camera van je telefoon en tik in Telegram op Start. Zet daarna een max op het dashboard, dan krijg je een bericht zodra er een iPad onder die prijs verschijnt.');
  assert.equal(within(popup).queryByText('Zo komt een deal binnen'), null, 'no sample without a max');
  await user.click(within(popup).getByRole('button', { name: 'Niet nu' }));
  await waitFor(() => assert.equal(screen.queryByRole('dialog'), null));
});
test('a first max on the dashboard turns alerts on when Telegram is linked, and not when it isn’t', async () => {
  for (const linked of [true, false]) {
    cleanup();
    const f = fixture(); populateDeals(f.deals);
    if (linked) f.setChat('linked', 'Sam');
    f.data.watches[0].config.notifications.max_price_eur = null;
    f.data.watches[0].config.notifications.enabled = false;
    f.deals.market = [24000, 28000, 33000].map((cents, i) => ({ id: `m${i}`, title: `PS5 ${i}`, url: `https://www.marktplaats.nl/v/m${i}`, city: 'Utrecht', price_cents: cents, first_seen_ms: Date.now() }));
    render(<App api={f.api} pollInterval={100000} />);
    const market = await screen.findByRole('region', { name: 'De markt nu' });
    const ruler = market.querySelector('.ruler') as HTMLElement;
    ruler.getBoundingClientRect = () => ({ left: 0, right: 300, width: 300, top: 0, bottom: 128, height: 128, x: 0, y: 0, toJSON: () => ({}) });
    fireEvent.pointerDown(ruler, { button: 0, clientX: 150, pointerId: 1, pointerType: 'mouse' });
    fireEvent.pointerUp(ruler, { button: 0, clientX: 150, pointerId: 1, pointerType: 'mouse' });
    fireEvent.click(await within(market).findByRole('button', { name: 'Opslaan' }));
    await screen.findByText(/Je max voor “PS5” is nu/);
    const put = f.requests.find(r => r.method === 'PUT')!;
    assert.ok(put.body.config.notifications.max_price_eur > 0);
    assert.equal(put.body.config.notifications.enabled, linked, linked ? 'linked: alerts on' : 'not linked: alerts stay off');
  }
});
test('a popup that can’t load the Telegram link goes quietly', async () => {
  const f = fixture(), user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await user.click(await screen.findByRole('button', { name: 'Producten', exact: true }));
  f.control.telegramDown = true;
  await user.type(screen.getByLabelText('Wat wil je hierna goedkoop hebben?'), 'iPad onder €300{Enter}');
  await user.click(await screen.findByRole('button', { name: /^Volg iPad tot €\s300$/ }));
  await screen.findByText(/Je volgt nu “iPad”/);
  await act(async () => { await new Promise(resolve => setTimeout(resolve, 60)); });
  assert.equal(screen.queryByRole('dialog', { name: 'Wil je een bericht bij een deal?' }), null);
  // It asks again with the next product, not later on its own.
  f.control.telegramDown = false;
  await act(async () => { await new Promise(resolve => setTimeout(resolve, 60)); });
  assert.equal(screen.queryByRole('dialog'), null);
});
test('with Telegram linked already, a new product asks nothing', async () => {
  const f = fixture(), user = userEvent.setup();
  f.setChat('linked', 'Sam');
  render(<App api={f.api} pollInterval={25} />);
  await user.click(await screen.findByRole('button', { name: 'Producten', exact: true }));
  await user.type(screen.getByLabelText('Wat wil je hierna goedkoop hebben?'), 'iPad onder €300{Enter}');
  await user.click(await screen.findByRole('button', { name: /^Volg iPad tot €\s300$/ }));
  await screen.findByText(/Je volgt nu “iPad”/);
  await waitFor(() => assert.ok(f.requests.filter(r => r.path === '/api/account/telegram').length > 0));
  await act(async () => { await new Promise(resolve => setTimeout(resolve, 60)); });
  assert.equal(screen.queryByRole('dialog', { name: 'Wil je een bericht bij een deal?' }), null);
  assert.equal(screen.queryByText('Gekoppeld met Telegram · Sam'), null);
});
test('the add prompt splits product and price like the server does', async () => {
  const { parsePrompt } = await import('../src/AddProduct');
  assert.deepEqual(parsePrompt('PS5 Slim onder €300'), { query: 'PS5 Slim', max: '300' });
  assert.deepEqual(parsePrompt('Ik zoek een goedkope Mac mini M4 voor 450 euro'), { query: 'Mac mini M4', max: '450' });
  assert.deepEqual(parsePrompt('Switch OLED'), { query: 'Switch OLED', max: '' });
});

test('polling preserves unsaved input and save persists with the revision', async () => {
  const { user, data, requests } = await setup();
  await user.click(screen.getByRole('button', { name: 'PS5 bewerken' }));
  const input = screen.getByLabelText('Product of zoekterm');
  await user.clear(input); await user.type(input, 'PS5 slim');
  assert.equal((screen.getByRole('button', { name: 'Begin met volgen' }) as HTMLButtonElement).disabled, true);
  await act(async () => { data.watches[0].status.products = 42; await new Promise(resolve => setTimeout(resolve, 60)); });
  assert.equal((input as HTMLInputElement).value, 'PS5 slim');
  await user.click(screen.getByRole('button', { name: 'Wijzigingen opslaan' }));
  await screen.findByText('Productinstellingen opgeslagen en toegepast.');
  assert.equal(requests.find(r => r.method === 'PUT')?.body.revision, 1);
  assert.equal(data.watches[0].config.search.query, 'PS5 slim');
});
test('validation reveals the affected tab, focuses the field and associates its error', async () => {
  const { user, requests } = await setup();
  await user.click(screen.getByRole('button', { name: 'PS5 bewerken' }));
  await user.click(screen.getByRole('tab', { name: 'Meldingen' }));
  fireEvent.change(screen.getByLabelText('Wachtende meldingen vervallen na (minuten)'), { target: { value: '0' } });
  await user.click(screen.getByRole('tab', { name: 'Zoeken' }));
  await user.click(screen.getByRole('button', { name: 'Wijzigingen opslaan' }));
  const input = screen.getByLabelText('Wachtende meldingen vervallen na (minuten)');
  assert.equal(document.activeElement, input);
  assert.equal(input.getAttribute('aria-invalid'), 'true');
  assert.match(input.getAttribute('aria-describedby')!, /alert-age-error/);
  assert.equal(requests.filter(r => r.method === 'PUT').length, 0);
});
test('tabs support arrow keys, Home and End', async () => {
  const { user } = await setup();
  await user.click(screen.getByRole('button', { name: 'PS5 bewerken' }));
  screen.getByRole('tab', { name: 'Zoeken' }).focus();
  await user.keyboard('{ArrowRight}');
  assert.equal(document.activeElement, screen.getByRole('tab', { name: 'Volgen' }));
  await user.keyboard('{End}');
  assert.equal(screen.getByRole('tab', { name: 'Koopregels' }).getAttribute('aria-selected'), 'true', 'an admin has a fourth tab, the Koopregels');
  await user.keyboard('{ArrowLeft}');
  assert.equal(screen.getByRole('tab', { name: 'Meldingen' }).getAttribute('aria-selected'), 'true');
  assert.equal(screen.queryByRole('tab', { name: 'Bewaarde deals' }), null, 'deals are on the product page now');
  await user.keyboard('{Home}');
  assert.equal(document.activeElement, screen.getByRole('tab', { name: 'Zoeken' }));
});
test('native invalid input cannot silently clear an optional numeric filter', async () => {
  const { user, requests } = await setup();
  await user.click(screen.getByRole('button', { name: 'PS5 bewerken' }));
  const input = screen.getByLabelText('Maximale zoekprijs (€)') as HTMLInputElement;
  fireEvent.change(input, { target: { value: '100' } });
  input.setCustomValidity('Enter a valid number.');
  await user.click(screen.getByRole('button', { name: 'Wijzigingen opslaan' }));
  assert.equal(input.getAttribute('aria-invalid'), 'true');
  assert.equal(document.activeElement, input);
  assert.equal(requests.filter(r => r.method === 'PUT').length, 0);
});
test('stale edits are retained, controls disable and reload restores saved settings', async () => {
  const { user, data, control } = await setup();
  await user.click(screen.getByRole('button', { name: 'PS5 bewerken' }));
  fireEvent.change(screen.getByLabelText('Product of zoekterm'), { target: { value: 'My draft' } });
  await act(async () => { data.watches[0].revision = 2; data.watches[0].status.revision = 2; data.watches[0].config.search.query = 'Other tab'; await new Promise(resolve => setTimeout(resolve, 60)); });
  assert.equal((screen.getByLabelText('Product of zoekterm') as HTMLInputElement).value, 'My draft');
  assert.equal((screen.getByRole('button', { name: 'Begin met volgen' }) as HTMLButtonElement).disabled, true);
  control.failWrite = true;
  await user.click(screen.getByRole('button', { name: 'Wijzigingen opslaan' }));
  await screen.findByText(/settings changed in another tab; reload/);
  assert.equal((screen.getByLabelText('Product of zoekterm') as HTMLInputElement).value, 'My draft');
  control.failWrite = false;
  await user.click(screen.getByRole('button', { name: 'Opgeslagen versie laden' }));
  await waitFor(() => assert.equal((screen.getByLabelText('Product of zoekterm') as HTMLInputElement).value, 'Other tab'));
});
test('offline state keeps drafts and disables writes until reconnected', async () => {
  const { user, control } = await setup();
  await user.click(screen.getByRole('button', { name: 'PS5 bewerken' }));
  fireEvent.change(screen.getByLabelText('Product of zoekterm'), { target: { value: 'Offline draft' } });
  await act(async () => { control.offline = true; await new Promise(resolve => setTimeout(resolve, 60)); });
  assert.equal((screen.getByRole('button', { name: 'Wijzigingen opslaan' }) as HTMLButtonElement).disabled, true);
  assert.equal((screen.getByLabelText('Product of zoekterm') as HTMLInputElement).value, 'Offline draft');
  await act(async () => { control.offline = false; await new Promise(resolve => setTimeout(resolve, 60)); });
  assert.equal((screen.getByRole('button', { name: 'Wijzigingen opslaan' }) as HTMLButtonElement).disabled, false);
});
test('archive and undo preserve a paused watch', async () => {
  const { user, data } = await setup();
  await user.click(screen.getByLabelText('Meer acties voor PS5'));
  await user.click(screen.getByRole('button', { name: 'PS5 archiveren' }));
  await screen.findByRole('button', { name: 'Ongedaan maken' });
  assert.equal(data.watches.length, 0);
  await user.click(screen.getByRole('button', { name: 'Ongedaan maken' }));
  await screen.findByRole('button', { name: 'PS5 bewerken' });
  assert.equal(data.watches[0].config.monitor.enabled, false);
});
test('start/pause, manual check and blocked/cooldown states use existing Go routes', async () => {
  const { user, data, requests, control } = await setup();
  const following = () => screen.getByRole('switch', { name: 'PS5 volgen' });
  assert.equal(following().getAttribute('aria-checked'), 'false');
  // The switch is in the card's ⋯ menu. The card moves to Actief, and comes
  // back with its menu open and the focus on the switch.
  await user.click(screen.getByLabelText('Meer acties voor PS5'));
  await user.click(following());
  await waitFor(() => assert.equal(following().getAttribute('aria-checked'), 'true'));
  await waitFor(() => assert.equal(document.activeElement, following()));
  assert.equal((following().closest('details') as HTMLDetailsElement).open, true);
  await user.click(screen.getByRole('button', { name: 'Nu checken' }));
  await screen.findByText('De check voor “PS5” staat in de wachtrij.');
  assert.equal((following().closest('details') as HTMLDetailsElement).open, false, 'an action closes the menu');
  await user.click(screen.getByLabelText('Meer acties voor PS5'));
  await user.click(following());
  await waitFor(() => assert.equal(following().getAttribute('aria-checked'), 'false'));
  await user.click(await screen.findByRole('button', { name: 'PS5 bewerken' }));
  await user.click(screen.getByRole('button', { name: 'Nu checken' }));
  await screen.findByText('De check staat in de wachtrij. De status ververst vanzelf.');
  assert.ok(requests.some(r => r.path.endsWith('/check') && r.method === 'POST'));
  await act(async () => { data.watches[0].status.next_poll_ms = Date.now() + 60000; await new Promise(resolve => setTimeout(resolve, 60)); });
  assert.equal((screen.getByRole('button', { name: 'Nu checken' }) as HTMLButtonElement).disabled, true);
  await act(async () => { data.watches[0].status.blocked_reason = 'Access stopped'; await new Promise(resolve => setTimeout(resolve, 60)); });
  await user.click(screen.getByRole('button', { name: 'Stopreden wissen' }));
  await screen.findByText('cleared. Dit geldt voor alle producten.');
  assert.equal((screen.getByRole('button', { name: 'Nu checken' }) as HTMLButtonElement).disabled, true);
  // Only an admin can clear a stop, so a normal account doesn't get the button.
  await act(async () => { data.watches[0].status.blocked_reason = 'Access stopped'; control.role = 'user'; window.dispatchEvent(new window.Event('focus')); await new Promise(resolve => setTimeout(resolve, 60)); });
  assert.equal(screen.queryByRole('button', { name: 'Stopreden wissen' }), null);
});
test('the token draft survives navigation; saving sends only the token and says what it did', async () => {
  const { user, requests, data, control } = await setup();
  // Profiel's row says there is no bot yet.
  await user.click(screen.getByRole('button', { name: 'Profiel', exact: true }));
  await user.click(await screen.findByRole('button', { name: 'Telegram-bot Nog geen bot' }));
  assert.equal((screen.getByRole('button', { name: 'Token opslaan' }) as HTMLButtonElement).disabled, true, 'Nothing to save yet');
  assert.equal(screen.getByRole('link', { name: 'Open BotFather' }).getAttribute('href'), 'https://t.me/BotFather?text=/newbot');
  await user.type(screen.getByLabelText('Bottoken'), 'dummy-token');
  await user.click(screen.getByRole('button', { name: 'Producten', exact: true }));
  await openConnection(user, 'Telegram-bot');
  assert.equal((screen.getByLabelText('Bottoken') as HTMLInputElement).value, 'dummy-token');
  // The token is checked before it can be saved, and the check saves nothing.
  await screen.findByText('Gevonden');
  assert.ok(screen.getByText('@MonitorBot'));
  assert.deepEqual(requests.filter(r => r.path === '/api/telegram'), []);
  await user.click(screen.getByRole('button', { name: 'Token opslaan' }));
  const said = await screen.findByText('Token opgeslagen. Alle meldingen gaan via @MonitorBot.');
  await waitFor(() => assert.equal(document.activeElement, said, 'The focus goes to what the save said'));
  assert.deepEqual(requests.filter(r => r.path === '/api/telegram').map(r => r.body), [{ token: 'dummy-token' }]);
  assert.deepEqual(requests.filter(r => r.path === '/api/telegram/check').at(-1)?.body, { token: 'dummy-token' });
  // Working: the field is gone, three rows show your chat, the bot and the count.
  assert.equal(screen.queryByLabelText('Bottoken'), null);
  assert.ok(await screen.findByText('@MonitorBot'));
  assert.ok(screen.getByText('Jouw chat'));
  await act(async () => { data.telegram = { ...data.telegram, linked_chats: 37, blocked_chats: 2 }; await new Promise(resolve => setTimeout(resolve, 60)); });
  assert.ok(screen.getByText('37 mensen, 2 hebben de bot geblokkeerd'));
  // A token for another bot unlinks everyone, so the admin hears about it.
  control.savedBot = 'OtherBot';
  await user.click(screen.getByRole('button', { name: 'Token vervangen' }));
  await user.type(screen.getByLabelText('Bottoken'), 'other-token');
  await screen.findByText('@OtherBot');
  await user.click(screen.getByRole('button', { name: 'Token opslaan' }));
  await screen.findByText('Token opgeslagen. Alle meldingen gaan nu via @OtherBot, en iedereen moet opnieuw koppelen.');
  for (const gone of ['Zoek mijn chat', 'Testmelding sturen']) assert.equal(screen.queryByRole('button', { name: gone }), null);
  assert.equal(screen.queryByLabelText('Je chat-ID'), null);
  // Back on Profiel, the row says it works.
  await user.click(screen.getByRole('button', { name: /Terug naar je profiel/ }));
  assert.ok(await screen.findByRole('button', { name: 'Telegram-bot Werkt' }));
});
test('a token Telegram refuses says so and cannot be saved; Annuleren closes the field again', async () => {
  const { user, requests, control, data } = await setup();
  control.refuseToken = true;
  await openConnection(user, 'Telegram-bot');
  await user.type(screen.getByLabelText('Bottoken'), 'wrong-token');
  await screen.findByText('Telegram kent deze bottoken niet. Check hem bij BotFather.');
  assert.equal(screen.getByLabelText('Bottoken').getAttribute('aria-invalid'), 'true');
  assert.equal((screen.getByRole('button', { name: 'Token opslaan' }) as HTMLButtonElement).disabled, true);
  assert.deepEqual(requests.filter(r => r.path === '/api/telegram'), []);
  // With a working bot the field only opens on request, and Annuleren drops the draft.
  await act(async () => { data.telegram = { ...data.telegram, token_configured: true, token_state: 'saved', bot: 'MonitorBot' }; window.dispatchEvent(new window.Event('focus')); await new Promise(resolve => setTimeout(resolve, 60)); });
  await user.clear(screen.getByLabelText('Bottoken'));
  await waitFor(() => assert.equal(screen.queryByLabelText('Bottoken'), null));
  await user.click(screen.getByRole('button', { name: 'Token vervangen' }));
  assert.ok(screen.getByText(/^Een token van een andere bot ontkoppelt iedereen\. Het token staat versleuteld in de database/));
  await user.type(screen.getByLabelText('Bottoken'), 'x');
  await user.click(screen.getByRole('button', { name: 'Annuleren' }));
  assert.equal(screen.queryByLabelText('Bottoken'), null);
});
test('a token the server can no longer read asks to paste it again', async () => {
  const f = fixture(), user = userEvent.setup();
  f.data.telegram = { ...f.data.telegram, token_configured: false, token_state: 'unreadable', bot: 'MonitorBot' };
  render(<App api={f.api} pollInterval={100000} />);
  // Profiel's row says so before it is opened.
  await user.click(await screen.findByRole('button', { name: 'Profiel', exact: true }));
  await user.click(await screen.findByRole('button', { name: 'Telegram-bot Token onleesbaar' }));
  await screen.findByText('We kunnen het opgeslagen token niet meer lezen: het is versleuteld met een sleutel die de server niet meer heeft. Plak het opnieuw. Tot dan gaan er geen Telegram-meldingen uit.');
  assert.equal(screen.queryByText('Werkt'), null);
  const field = screen.getByLabelText(/^Bottoken/) as HTMLInputElement;
  assert.equal(field.placeholder, 'Plak het token');
  assert.equal(screen.queryByRole('link', { name: 'Open BotFather' }), null, 'The same token again, not a new bot');
  assert.ok(screen.getByText(/^Een token van een andere bot ontkoppelt iedereen/));
  await user.type(field, 'dummy-token');
  await screen.findByText('Gevonden');
  await user.click(screen.getByRole('button', { name: 'Token opslaan' }));
  await screen.findByText('Token opgeslagen. Alle meldingen gaan via @MonitorBot.');
  await user.click(screen.getByRole('button', { name: /Terug naar je profiel/ }));
  assert.ok(await screen.findByRole('button', { name: 'Telegram-bot Werkt' }));
});
test('a saved AI key the server can no longer read asks to paste it again', async () => {
  const f = fixture(), user = userEvent.setup();
  Object.assign(f.ai, { key: 'unreadable', key_hint: 'abcd' });
  render(<App api={f.api} pollInterval={100000} />);
  await openConnection(user, 'AI-scamcheck');
  await screen.findByText('Sleutel onleesbaar: deze server kan de opgeslagen sleutel niet openen. Plak haar opnieuw.');
  assert.ok(screen.getByText('Uit: de sleutel is onleesbaar. Meldingen krijgen de score van de regels.'));
  await user.type(screen.getByLabelText('API-sleutel'), 'sk-proj-NEW_KEY_0123456789wxyz');
  await user.click(screen.getByRole('button', { name: 'Sleutel opslaan' }));
  await screen.findByText('Sleutel opgeslagen. De volgende check gebruikt haar.');
  assert.equal(screen.queryByText(/^Sleutel onleesbaar/), null);
  assert.equal((screen.getByLabelText('API-sleutel') as HTMLInputElement).value, '', 'the key leaves the field');
  assert.equal((screen.getByLabelText('API-sleutel') as HTMLInputElement).placeholder, 'Opgeslagen (…wxyz)');
  assert.deepEqual(f.requests.filter(r => r.path.startsWith('/api/ai/')).map(r => r.path), ['/api/ai/key']);
});
test('an admin finds the shared connections under Profiel, each on its own page; a normal account has none', async () => {
  const f = fixture(), user = userEvent.setup();
  render(<App api={f.api} pollInterval={100000} />);
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  assert.equal(screen.queryByRole('button', { name: 'Koppelingen', exact: true }), null, 'No tab or menu item of its own');
  await user.click(screen.getByRole('button', { name: 'Profiel', exact: true }));
  const group = within(await screen.findByRole('region', { name: 'Koppelingen' }));
  assert.deepEqual(group.getAllByRole('button').map(button => button.querySelector('.connection-name')?.textContent), ['Telegram-bot', 'AI-scamcheck', 'Marktplaats']);
  await user.click(group.getByRole('button', { name: /^AI-scamcheck/ }));
  assert.ok(await screen.findByRole('heading', { level: 2, name: 'AI-scamcheck' }));
  assert.ok(await screen.findByRole('button', { name: 'Sleutel opslaan' }));
  assert.equal(screen.queryByLabelText('Bottoken'), null, 'Only the one connection');
  assert.equal(document.querySelector('.nav-profile')!.getAttribute('aria-current'), 'page', 'Still under Profiel');
  await user.click(screen.getByRole('button', { name: /Terug naar je profiel/ }));
  assert.ok(await screen.findByRole('region', { name: 'Koppelingen' }));
  await waitFor(() => assert.equal(document.activeElement, screen.getByRole('button', { name: /^AI-scamcheck/ }), 'Back on the row it came from'));
  // Made a normal account while on a connection's page: back to the dashboard.
  await user.click(screen.getByRole('button', { name: /^Marktplaats / }));
  await screen.findByRole('heading', { level: 2, name: 'Marktplaats' });
  f.control.role = 'user';
  await act(async () => { window.dispatchEvent(new window.Event('focus')); });
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  cleanup(); window.history.replaceState(null, '', '/'); resetNavigation();
  const g = fixture(); g.control.requireSignIn = true; g.control.signedIn = true; g.control.role = 'user';
  render(<App api={g.api} pollInterval={100000} />);
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  await user.click(screen.getByRole('button', { name: 'Profiel', exact: true }));
  await screen.findByRole('heading', { level: 2, name: 'Profiel' });
  assert.equal(screen.queryByRole('region', { name: 'Koppelingen' }), null, 'The shared connections stay with the admins');
});
test('a bot name without a token is not ready', async () => {
  const f = fixture(), user = userEvent.setup();
  f.data.telegram = { ...f.data.telegram, token_configured: false, token_state: 'none', bot: 'MonitorBot' };
  render(<App api={f.api} pollInterval={100000} />);
  await user.click(await screen.findByRole('button', { name: 'Profiel', exact: true }));
  const badge = within(await screen.findByRole('button', { name: 'Telegram-bot Nog geen bot' })).getByText('Nog geen bot');
  assert.ok(badge.classList.contains('badge'));
  assert.equal(screen.queryByText('Werkt'), null);
});
// The tab a click on Koppel Telegram opens.
const alertsSwitch = () => screen.getByLabelText(/^Stuur meldingen/) as HTMLInputElement;
async function openAlertsTab(f: ReturnType<typeof fixture>, user: ReturnType<typeof userEvent.setup>) {
  render(<App api={f.api} pollInterval={25} />);
  await user.click(await screen.findByRole('button', { name: 'Producten', exact: true }));
  await user.click(await screen.findByRole('button', { name: 'PS5 bewerken' }));
  await user.click(screen.getByRole('tab', { name: 'Meldingen' }));
}
test('Koppel Telegram opens the sheet with the code, waits for the chat, shows the link, and unlinking turns the switch off', async () => {
  const f = fixture(), user = userEvent.setup();
  f.data.watches[0].config.notifications.max_price_eur = 300;
  await openAlertsTab(f, user);
  await screen.findByText(/zodra er een PS5 onder €\s300 verschijnt\.$/);
  assert.ok(screen.getByText('Je hebt de Telegram-app nodig. Je telefoonnummer zien wij niet.'));
  assert.equal(alertsSwitch().checked, false);
  assert.ok(screen.getByText('Koppel eerst Telegram.'));

  await user.click(screen.getByRole('button', { name: 'Koppel Telegram' }));
  const sheet = await screen.findByRole('dialog', { name: 'Wil je een bericht bij een deal?' });
  const qr = await within(sheet).findByRole('img', { name: 'QR-code die Telegram opent' });
  assert.equal(qr.tagName.toLowerCase(), 'svg');
  assert.equal(qr.querySelector('path')?.getAttribute('d'), 'M0 0h1v1h-1zM1 1h1v1h-1z');
  assert.ok(within(sheet).getByText('Wacht op Start in Telegram…'));

  act(() => f.setChat('linked', 'Sam'));
  await within(sheet).findByRole('heading', { name: 'Gekoppeld met Telegram · Sam' }, { timeout: 5000 });
  await user.click(within(sheet).getByRole('button', { name: 'Klaar' }));
  await waitFor(() => assert.equal(screen.queryByRole('dialog'), null));
  assert.ok(screen.getByText('Gekoppeld met Telegram · Sam'));
  assert.ok(screen.getByText('Meldingen komen in je chat met @MonitorBot.'));
  await waitFor(() => assert.equal(alertsSwitch().checked, true), { timeout: 3000 });
  assert.ok(screen.getByText(/^Bij een deal onder je maximumprijs van €\s300\.$/));

  // The form followed the new revision, so a save goes through. The fixture checks it.
  fireEvent.change(screen.getByLabelText('Product of zoekterm'), { target: { value: 'PS5 Slim' } });
  assert.equal((screen.getByRole('button', { name: 'Ontkoppelen' }) as HTMLButtonElement).disabled, true);
  assert.ok(screen.getByText('Sla eerst je wijzigingen op.'));
  await user.click(document.getElementById('save')!);
  await waitFor(() => assert.equal((screen.getByRole('button', { name: 'Ontkoppelen' }) as HTMLButtonElement).disabled, false));

  await user.click(screen.getByRole('button', { name: 'Stuur een testmelding' }));
  await screen.findByText('Testmelding verstuurd. Kijk in Telegram.');
  await user.click(screen.getByRole('button', { name: 'Ontkoppelen' }));
  await screen.findByRole('button', { name: 'Koppel Telegram' });
  await waitFor(() => assert.equal(alertsSwitch().checked, false));
  assert.deepEqual(f.requests.filter(r => r.method === 'POST' && r.path.startsWith('/api/account/telegram')).map(r => r.path.split('/').at(-1)), ['link', 'test', 'unlink']);
});
test('a link that lands elsewhere moves a clean form along and leaves unsaved edits alone', async () => {
  const f = fixture(), user = userEvent.setup();
  f.data.watches[0].config.notifications.max_price_eur = 300;
  await openAlertsTab(f, user);
  await screen.findByRole('button', { name: 'Koppel Telegram' });
  act(() => f.setChat('linked', 'Sam'));
  await screen.findByText('Gekoppeld met Telegram · Sam', {}, { timeout: 3000 });
  await waitFor(() => assert.equal(alertsSwitch().checked, true));

  fireEvent.change(screen.getByLabelText('Product of zoekterm'), { target: { value: 'Unsaved' } });
  act(() => f.setChat('blocked', 'Sam'));
  await screen.findByText(/je hebt @MonitorBot geblokkeerd/, {}, { timeout: 3000 });
  assert.equal((screen.getByLabelText('Product of zoekterm') as HTMLInputElement).value, 'Unsaved');
  assert.equal(alertsSwitch().checked, true, 'Unsaved edits are not replaced');
  assert.equal((screen.getByRole('button', { name: 'Opnieuw koppelen' }) as HTMLButtonElement).disabled, true);
  assert.ok(screen.getByText('Sla eerst je wijzigingen op.'));
});
test('the dashboard asks once there is a product, until the chat is linked or the user says later', async () => {
  const f = fixture(), user = userEvent.setup();
  f.data.watches[0].config.notifications.max_price_eur = 300;
  const { unmount } = render(<App api={f.api} pollInterval={25} />);
  await screen.findByText(/^Mis geen deal\. Koppel Telegram, dan krijg je een bericht zodra er een PS5 onder €\s300 verschijnt\.$/);
  await user.click(screen.getByRole('button', { name: 'Later' }));
  await waitFor(() => assert.equal(screen.queryByText(/^Mis geen deal/), null));
  unmount();

  const again = render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('button', { name: 'Vernieuwen' });
  await waitFor(() => assert.ok(f.requests.some(r => r.path === '/api/account/telegram')));
  assert.equal(screen.queryByText(/^Mis geen deal/), null, 'Later holds on the next visit');
  again.unmount();

  window.localStorage.setItem('telegram-later-ms', String(Date.now() - 31 * 24 * 60 * 60 * 1000));
  const later = render(<App api={f.api} pollInterval={25} />);
  await screen.findByText(/^Mis geen deal/);

  await user.click(screen.getByRole('button', { name: 'Koppel Telegram' }));
  const sheet = await screen.findByRole('dialog', { name: 'Wil je een bericht bij een deal?' });
  await within(sheet).findByRole('img', { name: 'QR-code die Telegram opent' });
  act(() => f.setChat('linked', 'Sam'));
  await within(sheet).findByRole('heading', { name: 'Gekoppeld met Telegram · Sam' }, { timeout: 5000 });
  later.unmount();

  // Linked, there is nothing to ask.
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('button', { name: 'Vernieuwen' });
  await act(async () => { await new Promise(resolve => setTimeout(resolve, 60)); });
  assert.equal(screen.queryByText(/^Mis geen deal/), null);
  assert.equal(screen.queryByText('Gekoppeld met Telegram · Sam'), null);
});
test('without products the dashboard asks what, what it may cost and how far, then follows it and asks about Telegram', async () => {
  const f = fixture(), user = userEvent.setup();
  f.data.watches = [];
  render(<App api={f.api} pollInterval={100000} />);
  // Wat: one box, the eyes over it; no date heading, no other products.
  await screen.findByRole('heading', { level: 2, name: 'Stap 1 van 3: Wat zoek je?' });
  assert.equal(screen.queryByRole('button', { name: 'Terug' }), null, 'nothing to go back to');
  // A price alone names no product.
  const box = screen.getByRole('textbox', { name: 'Wat zoek je?' });
  await user.type(box, 'onder €300{Enter}');
  assert.ok(screen.getByText('Typ het product dat je zoekt.'));
  await user.clear(box);
  await user.type(box, 'PS5 Slim{Enter}');
  // Prijs: the price check runs while it asks; the good deal's top fills in the max.
  const price = await screen.findByRole('heading', { level: 2, name: 'Stap 2 van 3: Wat mag hij kosten?' });
  assert.equal(document.activeElement, price, 'each step arrives at its question');
  assert.deepEqual(f.requests.find(r => r.path === '/api/price-check')?.body, { query: 'PS5 Slim' });
  const max = screen.getByLabelText('Je maximumprijs in euro') as HTMLInputElement;
  await waitFor(() => assert.equal(max.value, '270'));
  assert.ok(screen.getByText('1 nu onder je max'));
  assert.ok(screen.getByRole('slider', { name: 'Je max op de liniaal' }));
  await user.clear(max);
  await user.type(max, 'abc');
  await user.click(screen.getByRole('button', { name: 'Verder' }));
  assert.ok(screen.getByText('Vul een bedrag in, zoals 300, of laat het leeg.'));
  await user.clear(max);
  await user.type(max, '300');
  await user.click(screen.getByRole('button', { name: 'Verder' }));
  // Afstand: a distance needs a postcode; back keeps what was chosen.
  await screen.findByRole('heading', { level: 2, name: /Hoe ver mag het zijn\?$/ });
  await user.click(screen.getByRole('button', { name: 'Terug' }));
  assert.equal((screen.getByLabelText('Je maximumprijs in euro') as HTMLInputElement).value, '300');
  await user.click(screen.getByRole('button', { name: 'Verder' }));
  assert.equal(screen.getByRole('button', { name: 'Heel Nederland' }).getAttribute('aria-pressed'), 'true', 'everywhere until a distance is chosen');
  await user.click(screen.getByRole('button', { name: '25 km' }));
  await user.click(screen.getByRole('button', { name: 'Start met zoeken' }));
  assert.ok(screen.getByText('Vul je postcode in, zoals 3512 JK, of kies Heel Nederland.'));
  assert.equal(f.requests.some(r => r.method === 'POST' && r.path === '/api/watches'), false);
  await user.type(screen.getByLabelText('Postcode'), '3512 JK');
  await user.click(screen.getByRole('button', { name: 'Start met zoeken' }));
  // Followed and started, and the Telegram question comes as after any new product.
  await screen.findByRole('dialog', { name: 'Wil je een bericht bij een deal?' });
  const created = f.requests.find(r => r.method === 'POST' && r.path === '/api/watches')!.body.config;
  assert.equal(created.search.query, 'PS5 Slim');
  assert.equal(created.notifications.max_price_eur, 300);
  assert.equal(created.search.postcode, '3512 JK');
  assert.equal(created.search.distance_meters, 25000);
  assert.ok(f.requests.some(r => r.path === '/api/watches/created/monitor' && r.body.action === 'start'));
  assert.equal(screen.queryByRole('heading', { level: 2, name: /Hoe ver mag het zijn\?$/ }), null, 'the dashboard is the normal one now');
});
test('the dashboard stays quiet without a product or without a bot', async () => {
  const noProducts = fixture();
  noProducts.data.watches = [];
  const first = render(<App api={noProducts.api} pollInterval={100000} />);
  const ask = await screen.findByRole('heading', { level: 2, name: /Wat zoek je\?$/ });
  // The question is the heading; the box keeps it as its name, with the eyes peeking over it.
  const box = ask.closest('.first-product')!.querySelector('.overview-peek')!;
  assert.ok(box.querySelector('.overview-peek-eyes svg.lookout[aria-hidden="true"]'));
  assert.equal(box.querySelector('label[for="first-prompt"]')?.className, 'visually-hidden');
  assert.ok(screen.getByRole('textbox', { name: 'Wat zoek je?' }));
  assert.equal(screen.queryByText(/^Mis geen deal/), null);
  first.unmount();

  const noBot = fixture();
  noBot.link.bot = '';
  render(<App api={noBot.api} pollInterval={100000} />);
  await screen.findByRole('button', { name: 'Vernieuwen' });
  await waitFor(() => assert.ok(noBot.requests.some(r => r.path === '/api/account/telegram')));
  await act(async () => { await new Promise(resolve => setTimeout(resolve, 20)); });
  assert.equal(screen.queryByText(/^Mis geen deal/), null);
});
test('a blocked bot shows on the dashboard, with the way back', async () => {
  const f = fixture(), user = userEvent.setup();
  f.setChat('blocked', 'Sam');
  window.localStorage.setItem('telegram-later-ms', String(Date.now()));
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByText('Telegram stuurt je geen meldingen meer: je hebt @MonitorBot geblokkeerd. Deblokkeer de bot in Telegram, of koppel opnieuw.');
  assert.equal(screen.queryByRole('button', { name: 'Later' }), null, 'Later is only for an account that never linked');
  await user.click(screen.getByRole('button', { name: 'Opnieuw koppelen' }));
  const sheet = await screen.findByRole('dialog', { name: 'Opnieuw koppelen' });
  await within(sheet).findByRole('img', { name: 'QR-code die Telegram opent' });
  assert.ok(within(sheet).getByText(/je hebt @MonitorBot geblokkeerd/));
  await user.click(within(sheet).getByRole('button', { name: 'Niet nu' }));
  await waitFor(() => assert.equal(screen.queryByRole('dialog'), null));
  await user.click(await screen.findByRole('button', { name: 'Ontkoppelen' }));
  await screen.findByRole('button', { name: 'Vernieuwen' });
  await waitFor(() => assert.equal(screen.queryByText(/geblokkeerd/), null));
});
test('a code the server refuses says so in the sheet, with a way to try again', async () => {
  const f = fixture(), user = userEvent.setup();
  f.control.linkError = 'Je hebt dit al een paar keer geprobeerd. Probeer het over een uur opnieuw.';
  await openAlertsTab(f, user);
  await user.click(await screen.findByRole('button', { name: 'Koppel Telegram' }));
  const sheet = await screen.findByRole('dialog', { name: 'Wil je een bericht bij een deal?' });
  await within(sheet).findByText(f.control.linkError);
  assert.equal(within(sheet).queryByRole('img', { name: 'QR-code die Telegram opent' }), null);
  f.control.linkError = '';
  await user.click(within(sheet).getByRole('button', { name: 'Probeer opnieuw' }));
  await within(sheet).findByRole('img', { name: 'QR-code die Telegram opent' });
  assert.equal(within(sheet).queryByRole('alert'), null);
});
test('a test the bot refuses because it is blocked turns the card into the blocked card', async () => {
  const f = fixture(), user = userEvent.setup();
  f.setChat('linked', 'Sam');
  await openAlertsTab(f, user);
  f.control.blockOnTest = true;
  await user.click(await screen.findByRole('button', { name: 'Stuur een testmelding' }));
  await screen.findByText(/je hebt @MonitorBot geblokkeerd/);
  assert.equal(screen.queryByText('Koppel eerst Telegram.', { selector: '.field-error' }), null);
});
test('linking Telegram asks proof first, then makes the code by itself (#158)', async () => {
  const f = fixture(), user = userEvent.setup();
  f.control.reauthFresh = false;
  await openAlertsTab(f, user);
  await user.click(await screen.findByRole('button', { name: 'Koppel Telegram' }));
  const sheet = await screen.findByRole('dialog', { name: 'Wil je een bericht bij een deal?' });
  await within(sheet).findByRole('heading', { name: 'Eerst even: ben jij het?' });
  assert.ok(within(sheet).getByText(/Je koppelt zo een Telegram-chat aan je account\. Typ eerst je wachtwoord/));
  const codes = () => f.requests.filter(r => r.method === 'POST' && r.path === '/api/account/telegram/link').length;
  assert.equal(codes(), 0, 'no code before the proof');
  await user.click(within(sheet).getByRole('button', { name: 'Ga verder' }));
  await within(sheet).findByText('Typ eerst je wachtwoord.');
  assert.equal(within(sheet).getByLabelText('Wachtwoord').getAttribute('aria-invalid'), 'true');
  await user.type(within(sheet).getByLabelText('Wachtwoord'), 'wrong one');
  await user.click(within(sheet).getByRole('button', { name: 'Ga verder' }));
  await within(sheet).findByText('Dit wachtwoord klopt niet.');
  await user.clear(within(sheet).getByLabelText('Wachtwoord'));
  await user.type(within(sheet).getByLabelText('Wachtwoord'), 'correct horse battery{Enter}');
  await within(sheet).findByRole('img', { name: 'QR-code die Telegram opent' });
  assert.equal(within(sheet).queryByRole('heading', { name: 'Eerst even: ben jij het?' }), null, 'the block goes once proved');
  assert.equal(codes(), 1);
});
test('the Telegram sheet starts at the password field when proof is missing, and asks again when the proof ran out with the code (#158)', async () => {
  const f = fixture(), user = userEvent.setup();
  f.control.reauthFresh = false;
  await openAlertsTab(f, user);
  await user.click(await screen.findByRole('button', { name: 'Koppel Telegram' }));
  const sheet = await screen.findByRole('dialog', { name: 'Wil je een bericht bij een deal?' });
  await within(sheet).findByRole('heading', { name: 'Eerst even: ben jij het?' });
  await waitFor(() => assert.equal(document.activeElement, within(sheet).getByLabelText('Wachtwoord')));
  f.control.codeMs = 50;
  await user.type(within(sheet).getByLabelText('Wachtwoord'), 'correct horse battery{Enter}');
  await within(sheet).findByRole('img', { name: 'QR-code die Telegram opent' });
  // The proof runs out with the code: the next code is refused, and the block comes back.
  f.control.reauthFresh = false;
  await within(sheet).findByRole('heading', { name: 'Eerst even: ben jij het?' }, { timeout: 3000 });
  assert.equal(within(sheet).queryByRole('alert'), null);
  f.control.codeMs = 600000;
  await user.type(within(sheet).getByLabelText('Wachtwoord'), 'correct horse battery{Enter}');
  await within(sheet).findByRole('img', { name: 'QR-code die Telegram opent' });
}, 10000);
test('the Telegram sheet asks for a code when the proof state can’t be loaded, and the server decides (#158)', async () => {
  const f = fixture(), user = userEvent.setup();
  f.control.reauthDown = true;
  await openAlertsTab(f, user);
  await user.click(await screen.findByRole('button', { name: 'Koppel Telegram' }));
  const sheet = await screen.findByRole('dialog', { name: 'Wil je een bericht bij een deal?' });
  await within(sheet).findByRole('img', { name: 'QR-code die Telegram opent' });
});
test('a Telegram sheet that can’t load the proof state, and is refused, says so and tries again (#158)', async () => {
  const f = fixture(), user = userEvent.setup();
  f.control.reauthDown = true; f.control.reauthFresh = false;
  await openAlertsTab(f, user);
  await user.click(await screen.findByRole('button', { name: 'Koppel Telegram' }));
  const sheet = await screen.findByRole('dialog', { name: 'Wil je een bericht bij een deal?' });
  await within(sheet).findByText('Bevestig eerst dat jij het bent.');
  f.control.reauthDown = false;
  await user.click(within(sheet).getByRole('button', { name: 'Probeer opnieuw' }));
  await within(sheet).findByRole('heading', { name: 'Eerst even: ben jij het?' });
  await user.type(within(sheet).getByLabelText('Wachtwoord'), 'correct horse battery{Enter}');
  await within(sheet).findByRole('img', { name: 'QR-code die Telegram opent' });
});
test('proof given elsewhere counts when the Telegram sheet opens again (#158)', async () => {
  const f = fixture(), user = userEvent.setup();
  f.control.reauthFresh = false; f.control.reauthClockBehind = true;
  await openAlertsTab(f, user);
  await user.click(await screen.findByRole('button', { name: 'Koppel Telegram' }));
  let sheet = await screen.findByRole('dialog', { name: 'Wil je een bericht bij een deal?' });
  await within(sheet).findByRole('heading', { name: 'Eerst even: ben jij het?' });
  await user.click(within(sheet).getByRole('button', { name: 'Niet nu' }));
  await waitFor(() => assert.equal(screen.queryByRole('dialog'), null));
  f.control.reauthFresh = true; // proved on another page meanwhile
  await user.click(await screen.findByRole('button', { name: 'Koppel Telegram' }));
  sheet = await screen.findByRole('dialog', { name: 'Wil je een bericht bij een deal?' });
  await within(sheet).findByRole('img', { name: 'QR-code die Telegram opent' });
  assert.equal(within(sheet).queryByRole('heading', { name: 'Eerst even: ben jij het?' }), null);
});
test('a browser clock that runs behind gets the proof block in the Telegram sheet once the server says so (#158)', async () => {
  const f = fixture(), user = userEvent.setup();
  f.control.reauthFresh = false; f.control.reauthClockBehind = true;
  await openAlertsTab(f, user);
  await user.click(await screen.findByRole('button', { name: 'Koppel Telegram' }));
  const sheet = await screen.findByRole('dialog', { name: 'Wil je een bericht bij een deal?' });
  await within(sheet).findByRole('heading', { name: 'Eerst even: ben jij het?' });
  assert.equal(within(sheet).queryByRole('alert'), null, 'no error, only the block');
  assert.equal(f.requests.filter(r => r.method === 'POST' && r.path === '/api/account/telegram/link').length, 1, 'asked once, not again and again');
});
test('without a password and with email off, the Telegram sheet can only be closed (#158)', async () => {
  const f = fixture(), user = userEvent.setup();
  f.control.reauthFresh = false; f.control.passwordSet = false; f.control.mail = false;
  await openAlertsTab(f, user);
  await user.click(await screen.findByRole('button', { name: 'Koppel Telegram' }));
  const sheet = await screen.findByRole('dialog', { name: 'Wil je een bericht bij een deal?' });
  await within(sheet).findByText(/De server stuurt nu geen e-mail/);
  assert.equal(within(sheet).queryByRole('button', { name: 'Ga verder' }), null);
  await user.click(within(sheet).getByRole('button', { name: 'Niet nu' }));
  await waitFor(() => assert.equal(screen.queryByRole('dialog'), null));
});
test('a code that runs out is replaced while the sheet is open', async () => {
  const f = fixture(), user = userEvent.setup();
  f.control.codeMs = 50;
  await openAlertsTab(f, user);
  await user.click(await screen.findByRole('button', { name: 'Koppel Telegram' }));
  const sheet = await screen.findByRole('dialog', { name: 'Wil je een bericht bij een deal?' });
  const codes = () => f.requests.filter(r => r.method === 'POST' && r.path === '/api/account/telegram/link').length;
  await waitFor(() => assert.ok(codes() >= 2), { timeout: 5000 });
  f.control.codeMs = 600000;
  await within(sheet).findByRole('img', { name: 'QR-code die Telegram opent' });
  assert.equal(within(sheet).queryByRole('alert'), null, 'no word about it');
}, 15000);
test('a clock that is off times the code from its arrival, instead of asking for one after another', async () => {
  const f = fixture(), user = userEvent.setup();
  f.control.serverBehindMs = 20 * 60 * 1000; // By this browser's clock every code ran out already.
  await openAlertsTab(f, user);
  await user.click(await screen.findByRole('button', { name: 'Koppel Telegram' }));
  const sheet = await screen.findByRole('dialog', { name: 'Wil je een bericht bij een deal?' });
  await within(sheet).findByRole('img', { name: 'QR-code die Telegram opent' });
  await act(async () => { await new Promise(resolve => setTimeout(resolve, 2500)); });
  assert.equal(f.requests.filter(r => r.method === 'POST' && r.path === '/api/account/telegram/link').length, 1);
  assert.ok(within(sheet).getByRole('img', { name: 'QR-code die Telegram opent' }));
}, 10000);
test('the ways into the bot: t.me for an iPhone, the app or the Play Store on Android, tg:// for Telegram Desktop', async () => {
  const { telegramLinks } = await import('../src/TelegramCard');
  assert.deepEqual(telegramLinks('https://t.me/MonitorBot?start=a-b_c'), {
    web: 'https://t.me/MonitorBot?start=a-b_c',
    desktop: 'tg://resolve?domain=MonitorBot&start=a-b_c',
    android: 'intent://resolve?domain=MonitorBot&start=a-b_c#Intent;scheme=tg;S.browser_fallback_url=https%3A%2F%2Fplay.google.com%2Fstore%2Fapps%2Fdetails%3Fid%3Dorg.telegram.messenger;end',
  });
});
test('a max typed with a comma reaches the server as a decimal', async () => {
  const { user, requests } = await setup();
  await user.click(screen.getByRole('button', { name: 'Product toevoegen' }));
  await user.type(screen.getByLabelText('Product en eventueel je maximumprijs'), 'Steam Deck{Enter}');
  await screen.findByText(/€\s260 – €\s340/);
  fireEvent.change(screen.getByLabelText('Maximumprijs (€)'), { target: { value: '249,50' } });
  await user.click(screen.getByRole('button', { name: /^Volg Steam Deck tot €\s249,50$/ }));
  await screen.findByText(/Je volgt nu “Steam Deck”/);
  assert.equal(requests.find(r => r.method === 'POST' && r.path === '/api/watches')?.body.config.notifications.max_price_eur, 249.5);
});
test('the ruler keeps its scale while you drag past the end, and a swipe to scroll leaves the max alone', () => {
  // A scale with room around the prices, a step of at least a euro, and sane edges.
  assert.deepEqual(rulerScale([]).ticks, []);
  const one = rulerScale([30000]);
  assert.ok(one.low < 30000 && one.high > 30000 && one.step >= 100);
  const wide = rulerScale([2200, 15000]);
  assert.equal(wide.low % wide.step, 0);
  assert.ok(wide.ticks.filter(t => t.big).length <= 8);
  const changes: number[] = [];
  const { container, rerender } = render(<Ruler prices={[22500, 26000, 30000, 34000]} value={30000} onChange={cents => changes.push(cents)} label="Max" />);
  const ruler = container.querySelector('.ruler') as HTMLElement;
  ruler.getBoundingClientRect = () => ({ left: 0, right: 300, width: 300, top: 0, bottom: 128, height: 128, x: 0, y: 0, toJSON: () => ({}) });
  const high = rulerScale([22500, 26000, 30000, 34000]).high;
  // The mouse goes far past the right end, again and again: the max stops at the end of the ruler.
  fireEvent.pointerDown(ruler, { button: 0, clientX: 900, pointerId: 1, pointerType: 'mouse' });
  for (let i = 0; i < 5; i++) {
    rerender(<Ruler prices={[22500, 26000, 30000, 34000]} value={changes.at(-1)!} onChange={cents => changes.push(cents)} label="Max" />);
    fireEvent.pointerMove(ruler, { clientX: 900, pointerId: 1, pointerType: 'mouse' });
  }
  assert.ok(changes.length > 0 && changes.every(cents => cents === high), changes.join(', '));
  fireEvent.pointerUp(ruler, { clientX: 900, pointerId: 1, pointerType: 'mouse' });
  // A finger swiping up the page doesn't set a max; a tap does.
  changes.length = 0;
  fireEvent.pointerDown(ruler, { button: 0, clientX: 100, clientY: 100, pointerId: 2, pointerType: 'touch' });
  fireEvent.pointerMove(ruler, { clientX: 102, clientY: 60, pointerId: 2, pointerType: 'touch' });
  fireEvent.pointerCancel(ruler, { pointerId: 2, pointerType: 'touch' });
  assert.deepEqual(changes, [], 'a vertical swipe scrolls the page');
  fireEvent.pointerDown(ruler, { button: 0, clientX: 150, clientY: 100, pointerId: 3, pointerType: 'touch' });
  fireEvent.pointerUp(ruler, { clientX: 150, clientY: 100, pointerId: 3, pointerType: 'touch' });
  assert.equal(changes.length, 1, 'a tap puts the eyes there');
});
test('a normal account links like an admin, and gets the switch on the add page', async () => {
  const f = fixture(), user = userEvent.setup();
  f.control.role = 'user';
  render(<App api={f.api} pollInterval={25} />);
  await user.click(await screen.findByRole('button', { name: 'Product toevoegen' }));
  fireEvent.change(await screen.findByLabelText('Product en eventueel je maximumprijs'), { target: { value: 'PS5 Slim' } });
  fireEvent.keyDown(screen.getByLabelText('Product en eventueel je maximumprijs'), { key: 'Enter' });
  await screen.findByText(/€\s260 – €\s340/);
  assert.equal(screen.queryByRole('switch'), null, 'no switch, and no long note, before Telegram is linked');
  act(() => f.setChat('linked', 'Sam'));
  const telegramSwitch = await screen.findByRole('switch', { name: 'Melding: Stuur me een Telegram-bericht bij een nieuwe deal' });
  assert.equal((telegramSwitch as HTMLInputElement).disabled, true, 'a message needs a max to compare with');
  assert.ok(screen.getByText('Kies eerst een max'));
});
test('discard dialog keeps edits when cancelled and discards only on confirmation', async () => {
  const { user } = await setup();
  await user.click(screen.getByRole('button', { name: 'PS5 bewerken' }));
  fireEvent.change(screen.getByLabelText('Product of zoekterm'), { target: { value: 'Unsaved' } });
  await user.click(screen.getByRole('button', { name: 'Terug naar alle producten' }));
  await screen.findByRole('dialog');
  await user.click(screen.getByRole('button', { name: 'Verder bewerken' }));
  assert.equal((screen.getByLabelText('Product of zoekterm') as HTMLInputElement).value, 'Unsaved');
  await user.click(screen.getByRole('button', { name: 'Terug naar alle producten' }));
  await user.click(screen.getByRole('button', { name: 'Wijzigingen weggooien' }));
  await screen.findByRole('button', { name: 'PS5 bewerken' });
});

test('a product card opens its own page with its deals; there is no Deals tab, and unsaved edits are protected', async () => {
  const { user, data, requests } = await setup();
  const second = structuredClone(data.watches[0]); second.id = 'mini'; second.config.search.query = 'Mac mini';
  await act(async () => { data.watches.push(second); await new Promise(resolve => setTimeout(resolve, 60)); });
  const nav = within(screen.getByRole('navigation', { name: 'Hoofdmenu' }));
  assert.equal(nav.queryByRole('button', { name: 'Deals', exact: true }), null);
  const navProducts = nav.getByRole('button', { name: 'Producten', exact: true });
  await user.click(navProducts);
  assert.equal(screen.queryByRole('button', { name: 'Bekijk deals' }), null, 'the card itself opens the deals');
  await user.click(screen.getByRole('button', { name: 'Mac mini' }));
  await screen.findByRole('heading', { level: 2, name: 'Mac mini' });
  assert.equal(navProducts.getAttribute('aria-current'), 'page', 'a product page belongs to Producten');
  await waitFor(() => assert.ok(requests.some(r => r.path === '/api/watches/mini/deals?view=saved&offset=0')));
  await user.click(screen.getByRole('button', { name: 'Product bewerken' }));
  fireEvent.change(screen.getByLabelText('Product of zoekterm'), { target: { value: 'Unsaved mini' } });
  await user.click(navProducts);
  await user.click(screen.getByRole('button', { name: 'Verder bewerken' }));
  assert.equal(document.activeElement, navProducts);
  assert.equal((screen.getByLabelText('Product of zoekterm') as HTMLInputElement).value, 'Unsaved mini');
  await user.click(navProducts);
  await user.click(screen.getByRole('button', { name: 'Wijzigingen weggooien' }));
  assert.ok(screen.getByRole('button', { name: 'Mac mini' }));
  // Back from a product page goes to Producten.
  await user.click(screen.getByRole('button', { name: 'Mac mini' }));
  await user.click(await screen.findByRole('button', { name: /Terug naar alle producten/ }));
  assert.ok(screen.getByRole('button', { name: 'PS5 bewerken' }));
  await openConnection(user, 'Telegram-bot');
  assert.ok(screen.getByRole('heading', { level: 2, name: 'Telegram-bot' }));
  assert.ok(screen.getByLabelText('Bottoken'));
  assert.equal(requests.some(r => r.method !== 'GET' && r.path !== '/api/telegram/check'), false);
});

test('Product bewerken on a product page comes back to that page', async () => {
  const { user } = await setup();
  await user.click(screen.getByRole('button', { name: 'PS5' }));
  await screen.findByRole('heading', { level: 2, name: 'PS5' });
  await user.click(screen.getByRole('button', { name: 'Product bewerken' }));
  assert.ok(await screen.findByRole('tab', { name: 'Zoeken' }));
  await user.click(screen.getByRole('button', { name: /Terug naar PS5/ }));
  await screen.findByRole('button', { name: 'Deals vernieuwen' });
  assert.equal(screen.queryByRole('tab', { name: 'Zoeken' }), null);
  assert.ok(screen.getByRole('button', { name: /Terug naar alle producten/ }));
});

test('a product page whose product is gone says so', async () => {
  const { user, data } = await setup();
  await user.click(screen.getByRole('button', { name: 'Producten', exact: true }));
  await user.click(screen.getByRole('button', { name: 'PS5' }));
  await screen.findByRole('heading', { level: 2, name: 'PS5' });
  await act(async () => { data.watches = []; await new Promise(resolve => setTimeout(resolve, 60)); });
  await screen.findByRole('heading', { level: 2, name: 'Dit product bestaat niet meer.' });
  assert.equal(screen.queryByRole('button', { name: 'Product bewerken' }), null);
});

test('archiving in another tab disables editor writes without losing the draft', async () => {
  const { user, data } = await setup();
  await user.click(screen.getByRole('button', { name: 'PS5 bewerken' }));
  fireEvent.change(screen.getByLabelText('Product of zoekterm'), { target: { value: 'Retain this draft' } });
  await act(async () => { data.watches = []; await new Promise(resolve => setTimeout(resolve, 60)); });
  assert.equal((screen.getByLabelText('Product of zoekterm') as HTMLInputElement).value, 'Retain this draft');
  assert.equal((screen.getByRole('button', { name: 'Wijzigingen opslaan' }) as HTMLButtonElement).disabled, true);
  assert.equal((screen.getByRole('button', { name: 'Begin met volgen' }) as HTMLButtonElement).disabled, true);
  await screen.findByText('Dit product is in een ander tabblad gearchiveerd. Ga terug naar alle producten.');
});

test('target price is the main setting and does not restrict search discovery', async () => {
  const { user, data } = await setup();
  await user.click(screen.getByRole('button', { name: 'PS5 bewerken' }));
  fireEvent.change(screen.getByLabelText('Jouw maximumprijs (€)'), { target: { value: '250' } });
  await user.click(screen.getByRole('button', { name: 'Wijzigingen opslaan' }));
  await screen.findByText('Productinstellingen opgeslagen en toegepast.');
  assert.equal(data.watches[0].config.notifications.max_price_eur, 250);
  assert.equal(data.watches[0].config.search.max_price_eur, null);
  assert.equal(data.watches[0].config.search.discovery, 'deals');
  assert.equal(data.watches[0].config.notifications.enabled, false);
});

test('price-first mode requires an alert ceiling while manual rules remain available', () => {
  const base = config();
  const draft = { ...toDraft(base), 'notifications-enabled': true };
  assert.throws(() => fromDraft(base, draft, true), (error: unknown) => error instanceof FieldError && error.field === 'notify-max');
  assert.equal(fromDraft(base, { ...draft, discovery: 'manual' }, true).search.discovery, 'manual');
});

function populateDeals(deals: DealsView) {
  const now = Date.now();
  deals.total = 1; deals.saved = 1;
  deals.items = [{ product: { id: 'm42', title: 'PS5 Slim Disc + 2 controllers', description: '', url: 'https://www.marktplaats.nl/v/games/m42-ps5', price_cents: 24000, price_type: 'FIXED', city: 'Utrecht', reserved: false, promoted: false }, facts: { family: 'ps5', model: 'PS5 Slim', edition: 'Disc', storage: '1 TB', extras: ['2 controllers mentioned'], warnings: [], eligible: true }, first_seen_ms: now, last_seen_ms: now, best_price_cents: 23000, saved_at_ms: now, saved_reason: 'At or below your alert price when saved', at_target: true, good_deal: false, stale: false, comparable_count: 3, median_cents: null, below_median_percent: 0 }];
}

test('dashboard is home, picks a product at the top, charts real prices and retains Products', async () => {
  const f = fixture(), user = userEvent.setup(); populateDeals(f.deals);
  f.deals.at_target = 1;
  f.data.watches[0].config.notifications.max_price_eur = 250;
  f.deals.items[0].median_cents = 30000; f.deals.items[0].comparable_count = 8; f.deals.items[0].below_median_percent = 20;
  const second = structuredClone(f.data.watches[0]); second.id = 'second'; second.config.search.query = 'Switch OLED';
  f.data.watches.push(second);
  const api: API = (path, method, body) => path.includes('/second/deals') ? Promise.resolve({ ...f.deals, items: [], total: 0, at_target: 0 } as any) : f.api(path, method, body);
  render(<App api={api} pollInterval={100000} />);
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  assert.equal(screen.getByRole('button', { name: 'Dashboard', exact: true }).getAttribute('aria-current'), 'page');
  assert.equal((screen.getByLabelText('Product') as HTMLSelectElement).value, 'default', 'with two products the name is a picker');
  await screen.findByRole('link', { name: 'PS5 Slim Disc + 2 controllers' });
  // The market on the ruler: the max as the eyes, the median marked.
  assert.match(screen.getByRole('slider', { name: 'Jouw max' }).getAttribute('aria-valuetext')!, /^Jouw max €\s250$/);
  assert.ok(screen.getByText(/^mediaan €\s300$/));
  assert.ok(screen.getByText(/Sleep de ogen om je max te verzetten/));
  // The four figures: the cheapest against the usual price, and how many fit under the max.
  const figures = Object.fromEntries(Array.from(document.querySelectorAll('.overview-stats > div'), item => [item.querySelector('dt')!.textContent, Array.from(item.querySelectorAll('dd'), dd => dd.textContent).join(' | ')]));
  assert.match(figures['Goedkoopste nu'], /^€\s240 \| 20% onder gewoon · Utrecht$/);
  assert.match(figures['Gewone prijs'], /^€\s300 \| uit 8 vergelijkbare$/);
  assert.match(figures['Onder je max'], /^1 van 1 \| goedkoopste €\s10 eronder$/);
  assert.equal(screen.queryByText('Scherp geprijsd.'), null, 'no verdict sentence');
  await user.selectOptions(screen.getByLabelText('Product'), 'second');
  await screen.findByText('Nu niets te koop dat past.');
  assert.equal(screen.queryByRole('link', { name: 'PS5 Slim Disc + 2 controllers' }), null);
  await user.selectOptions(screen.getByLabelText('Product'), 'default');
  await user.click(screen.getByRole('button', { name: 'Alle deals' }));
  await screen.findByRole('heading', { level: 2, name: 'PS5' });
  await waitFor(() => assert.ok(f.requests.some(r => r.path === '/api/watches/default/deals?view=saved&offset=0')));
  await user.click(screen.getByRole('button', { name: 'Producten', exact: true }));
  assert.ok(screen.getByRole('button', { name: 'PS5 bewerken' }));
  assert.equal(screen.getByRole('switch', { name: 'PS5 volgen' }).getAttribute('aria-checked'), 'false');
  assert.ok(within(screen.getByRole('article', { name: 'PS5' })).getByText(/€\s240/));
  assert.ok(within(screen.getByRole('article', { name: 'Switch OLED' })).getByText('Nog niets onder je max'));
  assert.equal(f.requests.some(r => r.method !== 'GET'), false);
});

test('the dashboard’s week line counts the week over all products and opens what it counts', async () => {
  const f = fixture(), user = userEvent.setup(); populateDeals(f.deals);
  const second = structuredClone(f.data.watches[0]); second.id = 'second'; second.config.search.query = 'Switch OLED';
  f.data.watches.push(second);
  const at = Date.now() - 3600000;
  const event = (kind: 'found' | 'price_drop' | 'scam_hidden', watch: string, query: string, item: string, price: number) => ({ kind, at_ms: at, price_cents: price, previous_cents: kind === 'price_drop' ? price + 2000 : null, title: `${query} ${item}`, city: 'Utrecht', item_id: item, watch_id: watch, query });
  Object.assign(f.week, { found: 2, price_drops: 1, scam_hidden: 0, events: [event('found', 'second', 'Switch OLED', 's1', 18000), event('price_drop', 'default', 'PS5', 'p1', 23000), event('found', 'default', 'PS5', 'p2', 24000)] });
  render(<App api={f.api} pollInterval={100000} />);
  const line = await screen.findByText((_, node) => node?.classList.contains('week-line') ?? false);
  assert.equal(line.textContent, 'Deze week: 2 nieuwe vondsten, 1 prijsdaling en 0 verdachte weggelaten.');
  assert.equal(within(line).queryByRole('button', { name: '0 verdachte weggelaten' }), null, 'a zero opens nothing');
  await user.click(within(line).getByRole('button', { name: '2 nieuwe vondsten' }));
  const sheet = screen.getByRole('dialog', { name: '2 nieuwe vondsten' });
  const rows = within(sheet).getAllByRole('listitem');
  assert.deepEqual(rows.map(row => row.querySelector('.week-product')?.textContent), ['Switch OLED', 'PS5']);
  assert.match(rows[0].textContent!, /Nieuwe vondst: €\s180/);
  // A row opens its product on the dashboard.
  await user.click(within(rows[0]).getByRole('button'));
  assert.equal(screen.queryByRole('dialog'), null);
  assert.equal((screen.getByLabelText('Product') as HTMLSelectElement).value, 'second');
  assert.equal(f.requests.filter(r => r.path === '/api/week').length, 1);

  // A quiet week says nothing at all.
  cleanup(); Object.assign(f.week, { found: 0, price_drops: 0, scam_hidden: 0, events: [] });
  render(<App api={f.api} pollInterval={100000} />);
  await screen.findByRole('link', { name: /PS5 Slim Disc/ });
  await waitFor(() => assert.equal(f.requests.filter(r => r.path === '/api/week').length, 2));
  assert.equal(document.querySelector('.week-line'), null);
});

test('dragging the eyes on the dashboard’s ruler asks before it saves the new max', async () => {
  const f = fixture(), user = userEvent.setup(); populateDeals(f.deals);
  f.data.watches[0].config.notifications.max_price_eur = 250;
  f.deals.items[0].median_cents = 30000; f.deals.items[0].comparable_count = 8; f.deals.items[0].below_median_percent = 20;
  f.deals.market = [24000, 26000, 28000, 31000, 33000].map((cents, i) => ({ id: `m${i}`, title: `PS5 ${i}`, url: `https://www.marktplaats.nl/v/m${i}`, city: 'Utrecht', price_cents: cents, first_seen_ms: Date.now() }));
  render(<App api={f.api} pollInterval={100000} />);
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  const slider = within(await screen.findByRole('region', { name: 'De markt nu' })).getByRole('slider', { name: 'Jouw max' });
  assert.equal(document.querySelectorAll('.overview-market .ruler-tag').length, 5, 'every listing of the market is a tag');
  assert.ok(document.querySelector('.overview-market .ruler-zone.is-good'), 'the good-deal stretch');
  assert.match(document.querySelector('.overview-market-note')!.textContent!, /^1 van 5 nu onder je max\./);
  assert.equal(screen.queryByRole('button', { name: 'Opslaan' }), null);

  // A drag only proposes; Terug goes back to the saved max.
  slider.focus(); await user.keyboard('{ArrowRight}');
  const proposed = Number(slider.getAttribute('aria-valuenow'));
  assert.ok(proposed > 250);
  assert.ok(screen.getByText(new RegExp(`^Max naar €\\s${proposed}\\?$`)));
  await user.click(screen.getByRole('button', { name: 'Terug' }));
  assert.equal(slider.getAttribute('aria-valuenow'), '250');
  assert.equal(f.requests.filter(r => r.method === 'PUT').length, 0);

  // Opslaan saves the max and nothing else, against the revision shown.
  slider.focus(); await user.keyboard('{ArrowRight}{ArrowRight}');
  const chosen = Number(slider.getAttribute('aria-valuenow'));
  await user.click(screen.getByRole('button', { name: 'Opslaan' }));
  await screen.findByText(new RegExp(`Je max voor “PS5” is nu €\\s${chosen}\\.`));
  const put = f.requests.find(r => r.method === 'PUT')!;
  assert.equal(put.path, '/api/watches/default');
  assert.equal(put.body.revision, 1);
  assert.equal(put.body.config.notifications.max_price_eur, chosen);
  assert.deepEqual({ ...put.body.config, notifications: { ...put.body.config.notifications, max_price_eur: 250 } }, { ...f.data.watches[0].config, notifications: { ...f.data.watches[0].config.notifications, max_price_eur: 250 } });
  await waitFor(() => assert.equal(screen.queryByRole('button', { name: 'Opslaan' }), null));
});

test('Te koop nu shows the cheapest six; the rest opens all deals, with the warnings the market brings', async () => {
  const f = fixture(), user = userEvent.setup(); populateDeals(f.deals);
  const possible = { level: 'possible' as const, score: 30, reasons: ['alleen verzenden'], seller: { name: 'Jan', checked: true, business: false, active_years: 0, reviews: 0, rating: 0, verified: [] } };
  f.deals.market = [24000, 25000, 26000, 27000, 28000, 29000, 30000, 31000].map((cents, i) => ({ id: i ? `m${i}` : 'm42', title: `PS5 ${i}`, url: `https://www.marktplaats.nl/v/m${i}`, city: 'Utrecht', price_cents: cents, first_seen_ms: Date.now(), ...(i === 5 ? { scam: possible } : {}) }));
  render(<App api={f.api} pollInterval={100000} />);
  const sale = within(await screen.findByRole('region', { name: 'Te koop nu' }));
  await sale.findByRole('link', { name: 'PS5 Slim Disc + 2 controllers' });
  assert.equal(sale.getAllByRole('listitem').length, 6);
  assert.ok(sale.getByText('Twijfelachtig · 30%'), 'a listing past the picks keeps its warning');
  await user.click(sale.getByRole('button', { name: 'Meer bij Alle deals' }));
  await waitFor(() => assert.ok(f.requests.some(r => r.path === '/api/watches/default/deals?view=all&offset=0')));
});

test('Biedkans: weeks-old listings above the max, with an offer between 70% and 88% of the asking price', () => {
  const now = Date.UTC(2026, 10, 13), day = 86400000;
  const listing = (id: string, cents: number, days: number) => ({ id, title: id, url: `https://www.marktplaats.nl/v/${id}`, city: 'Utrecht', price_cents: cents, first_seen_ms: now - days * day });
  const market = [listing('under', 24000, 30), listing('young', 27000, 13), listing('a', 27500, 14), listing('b', 32000, 40), listing('far', 40000, 60), listing('c', 33000, 20), listing('d', 34000, 20)];
  const chances = bidChances(market, 25000, undefined, now);
  // Under the max or too young is no chance; €400 would need an offer under 70%.
  assert.deepEqual(chances.map(c => [c.listing.id, c.days, c.bid]), [['a', 14, 24000], ['b', 40, 25000], ['c', 20, 25000]]);
  assert.deepEqual(bidChances(market, null, undefined, now), []);
});

test('the dashboard offers Biedkans with a message to copy, and draws those listings dashed', async () => {
  const f = fixture(), user = userEvent.setup(); populateDeals(f.deals);
  f.data.watches[0].config.notifications.max_price_eur = 250;
  f.deals.items[0].median_cents = 30000; f.deals.items[0].comparable_count = 8; f.deals.items[0].below_median_percent = 20;
  const old = Date.now() - 23 * 86400000;
  f.deals.market = [[24000, Date.now()], [28000, old], [31000, Date.now()]].map(([cents, seen], i) => ({ id: `m${i}`, title: `PS5 Slim ${i}`, url: `https://www.marktplaats.nl/v/m${i}`, city: 'Utrecht', price_cents: cents, first_seen_ms: seen }));
  let clipboard = '';
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: async (text: string) => { clipboard = text; } } });
  render(<App api={f.api} pollInterval={100000} />);
  const bids = await screen.findByRole('region', { name: 'Biedkans' });
  const rows = within(bids).getAllByRole('listitem');
  assert.equal(rows.length, 1);
  assert.match(rows[0].textContent!, /al minstens 23 dagen te koop · €\s30 boven je max/);
  assert.match(rows[0].textContent!, /Bied €\s245/);
  assert.equal(document.querySelectorAll('.overview-market .ruler-tag.is-old').length, 1);
  await user.click(within(rows[0]).getByRole('button', { name: 'Bericht opstellen' }));
  const sheet = screen.getByRole('dialog', { name: 'Bericht aan de verkoper' });
  assert.equal(document.activeElement, within(sheet).getByRole('button', { name: 'Kopieer bericht' }), 'copy first; no keyboard over the buttons');
  const message = within(sheet).getByLabelText('Je bericht') as HTMLTextAreaElement;
  assert.match(message.value, /^Hoi! Ik zag je PS5 Slim 1 in Utrecht\. Zou je €\s245 willen accepteren\?/);
  await user.clear(message); await user.type(message, 'Mag hij voor 240?');
  await user.click(within(sheet).getByRole('button', { name: 'Kopieer bericht' }));
  assert.equal(clipboard, 'Mag hij voor 240?');
  assert.ok(within(sheet).getByText(/^Gekopieerd/));
  assert.equal(within(sheet).getByRole('link', { name: 'Open op Marktplaats' }).getAttribute('href'), 'https://www.marktplaats.nl/v/m1');
  assert.equal(f.requests.some(r => r.method !== 'GET'), false, 'nothing is sent from here');
  await user.click(within(sheet).getByRole('button', { name: 'Sluiten' }));
  assert.equal(screen.queryByRole('dialog'), null);
  assert.equal(document.activeElement, within(rows[0]).getByRole('button', { name: 'Bericht opstellen' }));

  // A listing that goes while its message is open keeps the sheet and the text.
  await user.click(within(rows[0]).getByRole('button', { name: 'Bericht opstellen' }));
  await user.type(screen.getByLabelText('Je bericht'), ' Tot snel.');
  f.deals.market = f.deals.market!.filter(listing => listing.id !== 'm1');
  await user.click(screen.getByRole('button', { name: 'Vernieuwen' }));
  await waitFor(() => assert.equal(screen.queryByRole('region', { name: 'Biedkans' }), null));
  assert.match((screen.getByLabelText('Je bericht') as HTMLTextAreaElement).value, / Tot snel\.$/);
});

test('dashboard refresh failure retains observations and retry recovers', async () => {
  const f = fixture(), user = userEvent.setup(); populateDeals(f.deals);
  render(<App api={f.api} pollInterval={100000} />);
  await screen.findByRole('link', { name: /PS5 Slim Disc/ });
  assert.equal(document.querySelectorAll('.overview-stat-value')[1].textContent, '—', 'one listing has no usual price');
  assert.equal(document.querySelector('.ruler-median'), null, 'without a median the ruler has none');
  f.control.failDeals = true;
  await user.click(screen.getByRole('button', { name: 'Vernieuwen' }));
  await screen.findByText(/Sommige advertenties konden niet worden ververst/);
  assert.ok(screen.getByRole('link', { name: /PS5 Slim Disc/ }));
  f.control.failDeals = false;
  await user.click(screen.getByRole('button', { name: 'Vernieuwen' }));
  await waitFor(() => assert.equal(screen.queryByText(/Sommige advertenties konden niet worden ververst/), null));
});

test('dashboard hides old prices after settings change and rejects late responses', async () => {
  const f = fixture(); populateDeals(f.deals);
  const pending: ((value: DealsView) => void)[] = [];
  const api: API = path => path.includes('/history') || path === '/api/week' ? Promise.reject(new Error('not here')) : new Promise(resolve => pending.push(resolve as (value: DealsView) => void));
  const props = { api, data: f.data, online: true, working: false, selectedID: 'default', select: () => {}, action: () => {}, refresh: () => {} };
  const view = render(<OverviewWith {...props} />);
  const changed = structuredClone(f.data); changed.watches[0].revision++;
  view.rerender(<OverviewWith {...props} data={changed} />);
  await act(async () => pending[1]({ ...f.deals, items: [], total: 0 }));
  await act(async () => pending[0](f.deals));
  assert.equal(screen.queryByRole('link', { name: /PS5 Slim Disc/ }), null);
  assert.ok(screen.getByText('Nu niets te koop dat past.'));
});

test('the overview reports shared stops on the product', async () => {
  const f = fixture(); f.data.watches = [];
  const props = { api: f.api, data: f.data, online: true, working: false, selectedID: '', select: () => {}, action: () => {}, refresh: () => {} };
  const view = render(<OverviewWith {...props} />);
  const populated = fixture().data; populated.watches[0].config.monitor.enabled = true; populated.watches[0].status.state = 'stopped'; populated.shared.blocked_reason = 'Access denied';
  view.rerender(<OverviewWith {...props} data={populated} />);
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  assert.ok(screen.getByText(/Alle zoekopdrachten zijn gestopt: Access denied/));
  assert.equal(screen.getByRole('region', { name: 'Overzicht voor PS5' }).querySelector('.overview-check .badge')?.textContent, 'Gestopt');
});

test('opens saved deals from the dashboard and explains price, extras and uncertainty', async () => {
  const { user, deals, requests } = await setup();
  populateDeals(deals);
  await user.click(screen.getByRole('button', { name: 'PS5' }));
  const link = await screen.findByRole('link', { name: 'PS5 Slim Disc + 2 controllers' });
  assert.equal(link.getAttribute('target'), '_blank');
  assert.equal(link.getAttribute('rel'), 'noopener noreferrer');
  await screen.findByText('Onder je max', { selector: '.badge' });
  await screen.findByText(/Verkoper noemt: 2 controllers/);
  await screen.findByText(/Nog geen betrouwbare vergelijking/);
  assert.ok(requests.some(request => request.path === '/api/watches/default/deals?view=saved&offset=0'));
  assert.equal(requests.some(request => request.method !== 'GET'), false);
  await user.selectOptions(screen.getByLabelText('Toon'), 'review');
  await waitFor(() => assert.ok(requests.some(request => request.path.includes('view=review'))));
});

test('reserved deal picks are clearly labelled', async () => {
	const { user, deals } = await setup(); populateDeals(deals);
	deals.items[0].product.reserved = true;
	await user.click(screen.getByRole('button', { name: 'PS5' }));
	await screen.findByText('Gereserveerd');
});

test('deal refresh errors preserve loaded results and allow retry', async () => {
  const { user, deals, control } = await setup(); populateDeals(deals);
  await user.click(screen.getByRole('button', { name: 'PS5' }));
  await screen.findByRole('link', { name: /PS5 Slim Disc/ });
  control.failDeals = true;
  await user.click(screen.getByRole('button', { name: 'Deals vernieuwen' }));
  await screen.findByText(/Kon de deals niet verversen/);
  assert.ok(screen.getByRole('link', { name: /PS5 Slim Disc/ }));
  control.failDeals = false;
  await user.click(screen.getByRole('button', { name: 'Deals vernieuwen' }));
  await waitFor(() => assert.equal(screen.queryByText(/Kon de deals niet verversen/), null));
});

test('late deal responses cannot replace the selected view', async () => {
  const callbacks = new Map<string, (value: DealsView) => void>();
  const api: API = <T,>(path: string) => new Promise<T>(resolve => callbacks.set(path, resolve as (value: DealsView) => void));
  const user = userEvent.setup();
  render(<Deals api={api} watchID="default" revision={1} lastSuccess={0} dirty={false} online />);
  await user.selectOptions(screen.getByLabelText('Toon'), 'review');
  const empty: DealsView = { items: [], total: 0, saved: 0, review: 0, offset: 0, has_more: false, truncated: false, assessed_ms: Date.now() };
  await act(async () => { callbacks.get('/api/watches/default/deals?view=review&offset=0')!(empty); });
  await screen.findByText('Geen twijfelachtige advertenties gevonden.');
  const late = structuredClone(empty); populateDeals(late);
  await act(async () => { callbacks.get('/api/watches/default/deals?view=saved&offset=0')!(late); });
  assert.equal(screen.queryByRole('link', { name: /PS5 Slim Disc/ }), null);
});

test('a bid listing shows after the buy-now deal as Bieden, with a low start, just listed and no bids yet', async () => {
  const view: DealsView = { items: [], total: 0, saved: 0, review: 0, offset: 0, has_more: false, truncated: false, assessed_ms: Date.now() };
  populateDeals(view);
  const bid = structuredClone(view.items[0]);
  bid.product = { ...bid.product, id: 'm43', title: 'PS5 Slim Disc bieden', price_cents: 0, price_type: 'MIN_BID' };
  Object.assign(bid, { saved_at_ms: 0, saved_reason: '', at_target: false, best_price_cents: null, bid: { low_start: true, in_reach: true, fixed_median_cents: 38000, new: true, bids: 0, highest_cents: null } });
  const opened = structuredClone(bid);
  opened.product = { ...opened.product, id: 'm44', title: 'PS5 Pro bieden', price_cents: 30000 };
  opened.bid = { low_start: false, in_reach: true, fixed_median_cents: null, new: false, bids: 3, highest_cents: 32500 };
  view.items.push(bid, opened); view.total = 3; view.bids = 2;
  const api: API = async <T,>() => view as T;
  render(<Deals api={api} watchID="default" revision={1} lastSuccess={0} dirty={false} online />);
  await screen.findByRole('link', { name: 'PS5 Pro bieden' });
  const rows = [...document.querySelectorAll('.deal-row')];
  assert.deepEqual(rows.map(row => row.classList.contains('is-bid')), [false, true, true]);
  assert.match(screen.getByRole('status').textContent!, /^1 bewaarde deals · 2 met bieden · /);
  assert.match(rows[0].textContent!, /Onder je max/);
  assert.doesNotMatch(rows[0].textContent!, /Bieden/);
  // "Bieden vanaf € 0" says nothing: just Bieden, flagged.
  assert.match(rows[1].textContent!, /^Bieden/);
  assert.doesNotMatch(rows[1].textContent!, /vanaf/);
  assert.match(rows[1].textContent!, /Lage start · Net geplaatst · Nog geen bod/);
  assert.match(rows[1].textContent!, /Vaste prijs meestal €\s380\./);
  assert.match(rows[2].textContent!, /Bieden vanaf €\s300/);
  assert.match(rows[2].textContent!, /Hoogste bod €\s325 \(3 biedingen\)/);
  assert.doesNotMatch(rows[2].textContent!, /Lage start|Net geplaatst/);
});

test('scam signs are shown as warnings without hiding the listing', async () => {
  const f = fixture(), user = userEvent.setup(); populateDeals(f.deals);
  f.deals.items[0].scam = { level: 'likely', score: 60, reasons: ['seller has no bank, phone or ID verification', 'account is less than a year old'], seller: { name: 'Jan', checked: true, business: false, active_years: 0, reviews: 0, rating: 0, verified: [] } };
  render(<App api={f.api} pollInterval={100000} />);
  await screen.findByRole('link', { name: /PS5 Slim Disc/ });
  // The dashboard shows a pill and never uses a likely scam as the best price.
  assert.equal(screen.getByText('Verdacht · 60%').getAttribute('title'), 'seller has no bank, phone or ID verification; account is less than a year old');
  assert.ok(screen.getByText('Telt niet mee als beste prijs'));
  assert.ok(screen.getByRole('link', { name: /PS5 Slim Disc/ }).closest('.overview-pick.scam-likely'));
  assert.equal(document.querySelector('.overview-verdict'), null);
  assert.equal(screen.queryByRole('note'), null);
  // Opening a likely scam asks once more first.
  await user.click(screen.getByRole('link', { name: /PS5 Slim Disc/ }));
  const warning = within(await screen.findByRole('dialog', { name: 'Deze advertentie lijkt op oplichting' }));
  assert.ok(warning.getByText('account is less than a year old'));
  assert.equal(warning.getByRole('link', { name: 'Toch openen' }).getAttribute('href'), 'https://www.marktplaats.nl/v/games/m42-ps5');
  await user.click(warning.getByRole('button', { name: 'Terug' }));
  assert.equal(screen.queryByRole('dialog'), null);
  await user.click(screen.getByRole('button', { name: 'Alle deals' }));
  await screen.findByText('Verdacht', { selector: '.badge' });
  assert.match(screen.getByRole('note').textContent!, /^Alleen regels2 tekens van oplichting gevonden\.Wat we zagenWaarschuwing: seller has no bank, phone or ID verificationWaarschuwing: account is less than a year oldBetaal nooit buiten Marktplaats/);
  // Each reason gets the drawing of the sign it is about.
  assert.deepEqual(Array.from(document.querySelectorAll('.risk-checks li'), item => item.getAttribute('data-sign')), ['account', 'account']);
  assert.ok(screen.getByRole('img', { name: 'Scamkans 60%, verdacht, alleen regels' }));
  // Before the AI has looked, the stamp is provisional.
  assert.equal(document.querySelector('.risk-stamp')?.textContent, '60%voorlopigalleen regels');
  assert.ok(screen.getByText('Verkoper: Jan · account jonger dan 1 jaar · geen reviews · niet geverifieerd'));
  // Hiding likely scams is opt-in and says what it hid.
  await user.click(screen.getByRole('checkbox', { name: 'Verberg verdachte advertenties' }));
  assert.equal(screen.queryByRole('link', { name: /PS5 Slim Disc/ }), null);
  assert.match(screen.getByText(/verdachte advertentie verborgen/).textContent!, /^1 verdachte advertentie verborgen op deze pagina/);
  await user.click(screen.getByRole('checkbox', { name: 'Verberg verdachte advertenties' }));
  assert.ok(screen.getByRole('link', { name: /PS5 Slim Disc/ }));
});

test('each scam reason gets the drawing of its sign, by the rule’s key or by its words', async () => {
  const { signOf } = await import('../src/RiskCard');
  assert.equal(signOf('anything at all', 'far_corner'), 'far');
  assert.equal(signOf('moet vandaag nog betalen', 'pressure'), undefined, 'a rule without a sign gets a plain cross');
  assert.equal(signOf('Price far below market value'), 'tag');
  assert.equal(signOf('payment to a foreign bank account'), 'link');
  assert.equal(signOf('Vraagt om betaling naar een buitenlandse bankrekening'), 'link');
  assert.equal(signOf('seller has no bank, phone or ID verification'), 'account');
  assert.equal(signOf('alleen verzenden, niet ophalen'), 'parcel');
  assert.equal(signOf('Vaals: aan de rand van het land'), 'far');
  assert.equal(signOf('Beschrijving lijkt door AI geschreven'), undefined);
});

test('a trusted seller shows what checked out next to the score', async () => {
  const f = fixture(), user = userEvent.setup(); populateDeals(f.deals);
  f.deals.items[0].scam = { level: 'none', score: 0, percent: 5, source: 'ai', reasons: [],
    ai: { percent: 5, verdict: 'looks_normal', summary: 'Gewone advertentie.', reasons: [], ai_written_description: false, odd_details: [], checked_ms: 0 },
    seller: { name: 'Kees', checked: true, business: false, active_years: 6, reviews: 18, rating: 4.8, verified: ['bank', 'phone'] } };
  render(<App api={f.api} pollInterval={100000} />);
  await user.click(await screen.findByRole('button', { name: 'Alle deals' }));
  await screen.findByRole('img', { name: 'Scamkans 5%, lijkt normaal' });
  assert.equal(screen.getByRole('note').querySelectorAll('.risk-checks .pass').length, 4);
  assert.ok(screen.getByText(/bank, telefoon geverifieerd$/, { selector: 'li' }));
  assert.ok(screen.getByText(/18 reviews, gemiddeld 4,8\/5$/, { selector: 'li' }));
  assert.equal(screen.queryByText(/Betaal nooit/), null);
  // An ordinary listing links straight to Marktplaats, without a warning dialog.
  assert.equal(screen.getByRole('link', { name: /PS5 Slim Disc/ }).getAttribute('target'), '_blank');
  assert.equal(document.querySelector('.scam-dialog'), null);
});

test('listings new since the last visit are tagged and counted on the Producten tab', async () => {
  const f = fixture(); populateDeals(f.deals);
  render(<App api={f.api} pollInterval={100000} visit={Date.now() - 60000} />);
  await screen.findByRole('link', { name: /PS5 Slim Disc/ });
  assert.ok(screen.getByText('1 nieuw sinds je laatste bezoek'));
  assert.ok(within(screen.getByRole('region', { name: 'Overzicht voor PS5' })).getByText('1 nieuw'));
  assert.ok(screen.getByRole('button', { name: /^Producten, 1 nieuw$/ }));
});

test('the AI scam percentage is shown with its reasons', async () => {
  const f = fixture(), user = userEvent.setup(); populateDeals(f.deals);
  f.deals.items[0].scam = { level: 'likely', score: 45, percent: 88, source: 'ai', reasons: ["same photo as another seller's listing"],
    ai: { percent: 88, verdict: 'likely_scam', summary: 'Photo reused from another seller.', reasons: ['reused photo', 'shipping only from Vaals'], ai_written_description: true, odd_details: ['mentions courier insurance'], model: 'gpt-6-luna', checked_ms: Date.now() - 4 * 60000 },
    photo_matches: [{ item_id: 'm7', title: 'Mac mini', url: 'https://www.marktplaats.nl/v/m7', seller_name: 'Piet', seen_ms: Date.now() }, { item_id: 'x', title: 'Fake', url: 'https://evil.example/x', seller_name: 'Evil', seen_ms: 0 }],
    seller: { name: 'Jan', checked: true, business: false, active_years: 0, reviews: 0, rating: 0, verified: [] } };
  render(<App api={f.api} pollInterval={100000} />);
  await screen.findByRole('link', { name: /PS5 Slim Disc/ });
  assert.ok(screen.getByText('Verdacht · 88%'));
  assert.ok(screen.getByText('Photo reused from another seller.'));
  await user.click(screen.getByRole('button', { name: 'Alle deals' }));
  await screen.findByRole('img', { name: 'Scamkans 88%, verdacht' });
  assert.match(screen.getByRole('note').textContent!, /^AI-check · gpt-6-luna · 4 min geledenPhoto reused from another seller\.Wat we zagenWaarschuwing: reused photoWaarschuwing: shipping only from VaalsZelfde foto als PietBetaal nooit/);
  assert.deepEqual(Array.from(document.querySelectorAll('.risk-checks li'), item => item.getAttribute('data-sign')), ['photos', 'parcel', 'photos']);
  assert.equal(screen.getByRole('link', { name: 'Zelfde foto als Piet' }).getAttribute('href'), 'https://www.marktplaats.nl/v/m7');
  assert.equal(screen.queryByRole('link', { name: 'Zelfde foto als Evil' }), null);
  // Odd details are on a sticky note, the score is a stamp.
  assert.equal(document.querySelector('.risk-sticky')?.textContent, 'OpvallendBeschrijving lijkt door AI geschrevenmentions courier insurance');
  assert.equal(document.querySelector('.risk-stamp')?.textContent, '88%kans op oplichtingAI · gpt-6-luna');
  assert.equal((screen.getByText('Regelsignalen (1)').closest('details') as HTMLDetailsElement).open, false);
  assert.ok(screen.getByText('Beschrijving lijkt door AI geschreven'));
});

test('an admin pastes an OpenAI key, sees the spend, sends a test alert and removes the key', async () => {
  const f = fixture(), user = userEvent.setup();
  f.setChat('linked', 'Sam');
  f.data.telegram = { ...f.data.telegram, token_configured: true, token_state: 'saved', bot: 'MonitorBot' };
  render(<App api={f.api} pollInterval={100000} />);
  await openConnection(user, 'AI-scamcheck');
  await screen.findByText('Uit: er is nog geen API-sleutel. Meldingen krijgen de score van de regels.');
  const field = screen.getByLabelText('API-sleutel') as HTMLInputElement;
  assert.equal(field.type, 'password');
  assert.equal(field.placeholder, 'sk-…');
  assert.equal((screen.getByRole('button', { name: 'Sleutel opslaan' }) as HTMLButtonElement).disabled, true, 'nothing to save yet');
  assert.equal(screen.queryByRole('button', { name: 'Sleutel verwijderen' }), null);
  // OpenAI refuses it: the error at the field, which keeps what was typed.
  await user.type(field, 'sk-proj-BAD_KEY_0123456789');
  await user.click(screen.getByRole('button', { name: 'Sleutel opslaan' }));
  const refused = await screen.findByText('Deze sleutel werkt niet.');
  assert.equal(refused.className, 'field-error');
  assert.equal(field.getAttribute('aria-invalid'), 'true');
  await user.clear(field);
  assert.equal(screen.queryByText('Deze sleutel werkt niet.'), null, 'typing clears the error');
  await user.type(field, 'sk-proj-GOOD_KEY_0123456789a1b2{Enter}');
  await screen.findByText('Sleutel opgeslagen. De volgende check gebruikt haar.');
  assert.equal(field.placeholder, 'Opgeslagen (…a1b2)');
  assert.ok(screen.getByText('Actief', { selector: '.ai-running' }));
  // The spend, in dollars.
  Object.assign(f.ai, { calls_today: 412, spent_today_micro_usd: 410_000, calls_month: 9650, spent_month_micro_usd: 9_800_000 });
  await user.click(screen.getByRole('button', { name: 'Stuur een test-scammelding' }));
  await screen.findByText('Test alert sent. Check Telegram.');
  assert.ok(await screen.findByText('412 checks · $0,41 van het dagbudget van $1,15'));
  assert.ok(screen.getByText('$9,80 · 9650 checks'));
  // Removing asks first.
  await user.click(screen.getByRole('button', { name: 'Sleutel verwijderen' }));
  const confirm = within(screen.getByRole('group', { name: 'Sleutel verwijderen' }));
  assert.equal(document.activeElement, confirm.getByRole('button', { name: 'Houden' }), 'the safe choice has the focus');
  await user.click(confirm.getByRole('button', { name: 'Sleutel verwijderen' }));
  await screen.findByText('Sleutel verwijderd.');
  assert.ok(screen.getByText('Uit: er is nog geen API-sleutel. Meldingen krijgen de score van de regels.'));
  assert.deepEqual(f.requests.filter(r => r.path.startsWith('/api/ai/')).map(r => r.path), ['/api/ai/key', '/api/ai/key', '/api/ai/test', '/api/ai/key/delete']);
  assert.ok(f.requests.every(r => !JSON.stringify(r.body ?? '').includes('GOOD_KEY') || r.path === '/api/ai/key'), 'the key goes only to /api/ai/key');
});

test('the AI card says why the checks are paused, with the budget in dollars', async () => {
  const { AI } = await import('../src/AI');
  const f = fixture();
  const midnight = new Date(); midnight.setHours(24, 0, 0, 0);
  Object.assign(f.ai, { key: 'saved', key_hint: 'a1b2', paused_until_ms: midnight.getTime(), pause_reason: 'budget', last_error: 'het dagbudget is op' });
  render(<AI api={f.api} telegramReady />);
  assert.ok(await screen.findByText('Gepauzeerd tot 00:00: het dagbudget van $1,15 is op. Tot dan krijgen meldingen de score van de regels.', { selector: '.ai-paused' }));
  cleanup();
  Object.assign(f.ai, { pause_reason: 'spend_limit', last_error: 'de limiet of het tegoed bij OpenAI is op' });
  render(<AI api={f.api} telegramReady />);
  assert.ok(await screen.findByText('Gepauzeerd tot 00:00: de limiet of het tegoed bij OpenAI is op. Tot dan krijgen meldingen de score van de regels.'));
  cleanup();
  Object.assign(f.ai, { paused_until_ms: 0, pause_reason: '', last_error: '', model: 'gpt-7-pro', priced: false });
  render(<AI api={f.api} telegramReady />);
  assert.ok(await screen.findByText('Uit: geen prijs bekend voor gpt-7-pro in AI_PRICES. Kies een ander model.'));
});

test('an admin changes the AI model on its card, with a key or not, and empty goes back to the default', async () => {
  const { AI } = await import('../src/AI');
  const f = fixture(), user = userEvent.setup();
  const modelShown = () => screen.getByRole('button', { name: 'Model wijzigen' }).closest('dd')!.textContent;
  render(<App api={f.api} pollInterval={100000} />);
  await openConnection(user, 'AI-scamcheck');
  // Without a key, the model can change already.
  await user.click(await screen.findByRole('button', { name: 'Model wijzigen' }));
  let field = screen.getByLabelText('Model') as HTMLInputElement;
  assert.equal(document.activeElement, field);
  assert.equal(field.value, '', 'no choice yet: the field is empty, with the default as its placeholder');
  assert.equal(field.placeholder, 'gpt-6-luna');
  assert.ok(screen.getByText('Leeg = standaard (gpt-6-luna). Alleen een model met een prijs in AI_PRICES. De volgende check gebruikt het nieuwe model.'));
  assert.equal(screen.queryByRole('button', { name: 'Sleutel opslaan' }), null, 'the field takes the place of the key');
  // Escape cancels and sends nothing.
  await user.type(field, 'gpt-7{Escape}');
  assert.equal(screen.queryByLabelText('Model'), null);
  assert.equal(document.activeElement, screen.getByRole('button', { name: 'Model wijzigen' }));
  assert.ok(screen.getByRole('button', { name: 'Sleutel opslaan' }));
  // A name the server refuses: its error at the field, which stays open.
  await user.click(screen.getByRole('button', { name: 'Model wijzigen' }));
  await user.type(screen.getByLabelText('Model'), 'gpt 7{Enter}');
  const refused = await screen.findByText(/^Vul een modelnaam in van hoogstens 64 tekens/);
  field = screen.getByLabelText('Model') as HTMLInputElement;
  assert.equal(refused.className, 'field-error');
  assert.equal(field.getAttribute('aria-invalid'), 'true');
  assert.match(field.getAttribute('aria-describedby')!, /ai-model-error/);
  // A model without a price: refused too.
  await user.clear(field);
  await user.type(field, 'gpt-7-pro{Enter}');
  await screen.findByText(/^Geen prijs bekend voor gpt-7-pro/);
  // Enter saves.
  await user.clear(field);
  assert.equal(screen.queryByText(/^Vul een modelnaam in/), null, 'typing clears the error');
  await user.type(field, 'gpt-7-mini{Enter}');
  await screen.findByText('Model opgeslagen. De checks gebruiken nu gpt-7-mini.');
  assert.equal(screen.queryByLabelText('Model'), null);
  assert.equal(modelShown(), 'gpt-7-mini Wijzigen');
  assert.equal(document.activeElement, screen.getByRole('button', { name: 'Model wijzigen' }));
  assert.deepEqual(f.requests.filter(r => r.path === '/api/ai/model').map(r => [r.method, r.body]), [['PUT', { model: 'gpt 7' }], ['PUT', { model: 'gpt-7-pro' }], ['PUT', { model: 'gpt-7-mini' }]]);

  // With a key: the field starts with the chosen model, and Opslaan with it empty goes back to the default.
  cleanup();
  Object.assign(f.ai, { key: 'saved', key_hint: 'a1b2' });
  render(<AI api={f.api} telegramReady />);
  await screen.findByRole('button', { name: 'Model wijzigen' });
  assert.equal(modelShown(), 'gpt-7-mini Wijzigen');
  await user.click(screen.getByRole('button', { name: 'Model wijzigen' }));
  field = screen.getByLabelText('Model') as HTMLInputElement;
  assert.equal(field.value, 'gpt-7-mini');
  assert.equal(screen.queryByRole('button', { name: 'Stuur een test-scammelding' }), null);
  await user.click(screen.getByRole('button', { name: 'Annuleren' }));
  assert.ok(screen.getByRole('button', { name: 'Stuur een test-scammelding' }), 'Annuleren brings the buttons back');
  await user.click(screen.getByRole('button', { name: 'Model wijzigen' }));
  await user.clear(screen.getByLabelText('Model'));
  await user.click(screen.getByRole('button', { name: 'Opslaan' }));
  await screen.findByText('Model opgeslagen. De checks gebruiken nu gpt-6-luna.');
  assert.equal(modelShown(), 'gpt-6-luna Wijzigen');
  assert.deepEqual(f.requests.filter(r => r.path === '/api/ai/model').at(-1)!.body, { model: '' });
});

test('the homepage scam example names the model the AI check uses now', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.aiModel = 'gpt-7-mini';
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByText(/^AI-check · gpt-7-mini · /);
  assert.equal(screen.queryAllByText(/AI-check · gpt-6-luna/).length, 0);
  assert.ok(screen.getByText('AI · gpt-7-mini', { selector: '.risk-stamp small' }), 'the stamp says it too');
  // An older server doesn't say: the example keeps gpt-6-luna.
  cleanup();
  f.control.aiModel = undefined;
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { name: /Stop met eeuwig zoeken/ });
  await screen.findByText(/^AI-check · gpt-6-luna · /);
});

test('unchecked sellers are labelled in the deal list only', async () => {
  const f = fixture(), user = userEvent.setup(); populateDeals(f.deals);
  f.deals.items[0].scam = { level: 'none', score: 0, reasons: [], seller: { name: 'Jan', checked: false, business: false, active_years: null, reviews: null, rating: 0, verified: [] } };
  render(<App api={f.api} pollInterval={100000} />);
  await screen.findByRole('link', { name: /PS5 Slim Disc/ });
  assert.equal(screen.queryByRole('note'), null);
  assert.equal(screen.queryByText('Verkoper nog niet gecheckt'), null);
  await user.click(screen.getByRole('button', { name: 'Alle deals' }));
  await screen.findByText('Verkoper nog niet gecheckt');
});

// English (#29): the signed-in app under /en/.
test('the signed-in dashboard at /en/ is in English', async () => {
  window.history.replaceState(null, '', '/en/');
  const f = fixture();
  render(<App api={f.api} pollInterval={100000} visit={null} />);
  await screen.findByRole('region', { name: 'Overview for PS5' });
  const nav = screen.getByRole('navigation', { name: 'Main navigation' });
  for (const name of ['Dashboard', 'Products', 'Price checker', 'Users', 'Profile']) assert.ok(within(nav).getByRole('button', { name, exact: true }));
  const title = screen.getByRole('heading', { level: 2, name: 'Dashboard' });
  assert.equal(title.id, 'page-title');
  assert.ok(title.classList.contains('visually-hidden'), 'the product heads the page; the title is for screen readers');
  assert.ok(screen.getByText('Cheapest now'));
  assert.ok(screen.getByRole('heading', { level: 4, name: 'For sale now' }));
  assert.ok(screen.getByRole('button', { name: 'Add product' }));
  assert.ok(screen.getByRole('button', { name: 'Collapse the sidebar' }));
  assert.equal(document.documentElement.lang, 'en');
});
test('deals in English use the English scam words', async () => {
  const { LangContext } = await import('../src/i18n');
  const view: DealsView = { items: [], total: 0, saved: 0, review: 0, offset: 0, has_more: false, truncated: false, assessed_ms: Date.now() };
  populateDeals(view);
  view.items[0].scam = { level: 'likely', score: 60, reasons: ['shipping only'], seller: { name: 'Jan', checked: true, business: false, active_years: 0, reviews: 18, rating: 4.8, verified: [] } };
  const api: API = async <T,>() => structuredClone(view) as T;
  render(<LangContext.Provider value="en"><Deals api={api} watchID="default" revision={1} lastSuccess={0} dirty={false} online /></LangContext.Provider>);
  await screen.findByRole('link', { name: /PS5 Slim Disc/ });
  assert.ok(screen.getByRole('heading', { name: 'Your shortlist' }));
  assert.ok(screen.getByText('Likely scam', { selector: '.badge' }));
  assert.ok(screen.getByRole('img', { name: 'Scam chance 60%, likely scam, rules only' }));
  assert.ok(screen.getByText('Rules only'));
  assert.ok(screen.getByText('Never pay outside Marktplaats or through a link the seller sends.'));
  assert.ok(screen.getByText('Seller: Jan · account under 1 year old · 18 reviews (4.8/5) · not verified'));
  assert.ok(screen.getByText(/^Seller mentions: 2 controllers/));
  assert.ok(screen.getByText('At or below your alert price when saved', { exact: false }));
  assert.ok(screen.getByRole('option', { name: 'Saved deals' }));
});
test('adding a product marks the good-deal band by its kind, in English too', async () => {
  window.history.replaceState(null, '', '/en/');
  const f = fixture(), user = userEvent.setup();
  // The server sends the ranges' labels in the page's language; only kind is stable.
  const api: API = async <T,>(path: string, method = 'GET', body?: unknown) => {
    const result = await f.api<any>(path, method, body);
    if (path === '/api/price-check') result.result.groups[0].ranges = [['fair', 'Fair price'], ['good_deal', 'Good deal'], ['lowball', 'Lowball']].map(([kind, label]) => ({ ...result.result.groups[0].ranges.find((r: { kind: string }) => r.kind === kind), label }));
    return result as T;
  };
  render(<App api={api} pollInterval={100000} visit={null} />);
  await screen.findByRole('region', { name: 'Overview for PS5' });
  await user.click(screen.getByRole('button', { name: 'Add product' }));
  await user.type(screen.getByLabelText('Product and, if you like, your max price'), 'Steam Deck under €300{Enter}');
  await screen.findByText('Usual asking price for “Steam Deck”');
  assert.equal(document.querySelector('.ruler-zone.is-good')?.textContent, 'Good deal');
  assert.equal(document.querySelectorAll('.ruler-zone').length, 1);
  assert.ok(screen.getByText(/Good deal €225 to €270/));
  assert.equal(screen.getByRole('slider', { name: 'Your max on the ruler' }).getAttribute('aria-valuetext'), 'Your max €300');
  await user.click(screen.getByRole('button', { name: 'Use €270 (good deal)' }));
  assert.equal((screen.getByLabelText('Max price (€)') as HTMLInputElement).value, '270');
});
test('the menu’s switch saves Dutch on the account and moves to the Dutch page', async () => {
  window.history.replaceState(null, '', '/en/');
  const f = fixture(), user = userEvent.setup();
  const api: API = async <T,>(path: string, method = 'GET', body?: unknown) => {
    if (path === '/api/account/language') { f.requests.push({ path, method, body }); return { required: false, authenticated: true, account: { email: 'me@example.com', owner: true, language: 'nl' } } as T; }
    return f.api<T>(path, method, body);
  };
  render(<App api={api} pollInterval={100000} visit={null} />);
  await screen.findByRole('navigation', { name: 'Main navigation' });
  await user.click(within((await appMenu(user)).getByRole('navigation', { name: 'Language' })).getByRole('link', { name: 'NL' }));
  await waitFor(() => assert.equal(window.location.pathname, '/'));
  assert.deepEqual(f.requests.filter(r => r.path === '/api/account/language').map(r => ({ method: r.method, body: r.body })), [{ method: 'PUT', body: { language: 'nl' } }]);
  await screen.findByRole('navigation', { name: 'Hoofdmenu' });
  assert.ok(screen.getByRole('button', { name: 'Producten', exact: true }));
});

test('the homepage turns drawn products and its button searches for the one in front', async () => {
  const f = fixture(); f.control.requireSignIn = true; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  const hunts = within(await screen.findByRole('group', { name: 'Waar jaag jij op?' }));
  assert.equal(document.querySelectorAll('.hunts img').length, 0, 'drawings, not photos');
  assert.equal(document.querySelectorAll('.hunt-item svg').length, 12);
  assert.equal(document.querySelector('.photo-credits'), null, 'no photo credits left in the footer');
  // 2D only: Safari draws a 3D-transformed drawing over the sticky header.
  const placed = () => Array.from(document.querySelectorAll<HTMLElement>('.hunt-item')).map(item => item.style.transform);
  await waitFor(() => assert.ok(placed().every(transform => transform.startsWith('translate('))), placed().join(' | '));
  const go = await hunts.findByRole('button', { name: 'Zoek een PS5 Slim' });
  await waitFor(() => assert.equal((go as HTMLButtonElement).disabled, false));
  await user.click(hunts.getByRole('button', { name: 'Volgende' }));
  await hunts.findByRole('button', { name: 'Zoek een Omafiets' });
  await user.click(hunts.getByRole('button', { name: 'Vorige' }));
  await user.click(hunts.getByRole('button', { name: 'Vorige' }));
  await user.click(await hunts.findByRole('button', { name: 'Zoek een Dyson V15' }));
  assert.equal(window.location.pathname, '/starten');
  assert.equal(new URLSearchParams(window.location.search).get('zoek'), 'Dyson V15');
});
// jsdom has no matchMedia, so motion is off: the pile stands still and no check comes in.
test('the homepage pile says the dashboard verdict and the Lookout on it moves your max', async () => {
  const f = fixture(); f.control.requireSignIn = true; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  const pile = within(await screen.findByRole('group', { name: 'Vergelijkbare advertenties op een prijslijn' }));
  assert.equal(document.querySelectorAll('.pile-tag').length, 23, 'a tag per comparable listing');
  assert.ok(screen.getByText('Scherp geprijsd.'));
  assert.ok(screen.getByText(/^De goedkoopste is €\s349: €\s51 onder je max en 32% onder de mediaan van 22 vergelijkbare advertenties\.$/));
  assert.equal(document.querySelector('.bargain-card, .overview-insight'), null, 'the dashboard card is gone from the homepage');
  const max = pile.getByRole('slider', { name: 'Jouw max' });
  assert.equal(max.getAttribute('aria-valuenow'), '400');
  max.focus();
  for (let i = 0; i < 6; i++) await user.keyboard('{ArrowLeft}');
  assert.equal(max.getAttribute('aria-valuenow'), '340');
  assert.match(max.getAttribute('aria-valuetext') ?? '', /^€\s340: Scherp, maar boven je max\.$/);
  assert.ok(screen.getByText(/€\s9 boven je max en 32% onder de mediaan/));
  await user.keyboard('{End}');
  assert.match(max.getAttribute('aria-valuetext') ?? '', /^€\s680: Scherp geprijsd\.$/);
});
test('the English homepage has English copy and its footer switch goes back to Dutch', async () => {
  const { searchIdeasFor } = await import('../src/landingDemo');
  window.history.replaceState(null, '', '/en/');
  const f = fixture(); f.control.requireSignIn = true; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { name: /Stop endlessly searching/ });
  assert.equal(document.querySelector('.landing')?.getAttribute('lang'), 'en');
  assert.ok(screen.getByText('Sharply priced.'), 'the pile says the verdict in English');
  assert.ok(screen.getByRole('heading', { name: 'Any questions?' }));
  assert.ok(within(screen.getByRole('list', { name: 'Questions' })).getByRole('button', { name: 'What does it cost?' }));
  assert.deepEqual(within(document.getElementById('hoe-het-werkt')!).getAllByRole('heading', { level: 3 }).map(heading => heading.textContent), ['1Say what you want', '2Our bot keeps looking', '3You get a heads-up']);
  assert.equal((await screen.findByRole('link', { name: 'Start for free' })).getAttribute('href'), '/en/start');
  assert.equal(screen.getByRole('link', { name: 'Log in' }).getAttribute('href'), '/en/log-in');
  const chips = within(screen.getByRole('group', { name: 'Examples' })).getAllByRole('button').map(chip => chip.textContent ?? '');
  assert.ok(chips.length === 4 && chips.every(chip => searchIdeasFor('en').includes(chip)), 'chips come from the English list');
  assert.equal(within(screen.getByRole('navigation', { name: 'Legal' })).getByRole('link', { name: 'Privacy policy' }).getAttribute('href'), '/en/privacy');
  const footer = within(document.querySelector('.landing-footer') as HTMLElement);
  const dutch = footer.getByRole('link', { name: 'Nederlands' });
  assert.equal(dutch.getAttribute('href'), '/'); assert.equal(dutch.getAttribute('hreflang'), 'nl'); assert.equal(dutch.getAttribute('lang'), 'nl');
  assert.equal(footer.queryByRole('link', { name: 'English' }), null, 'the current language is not a link');
  await user.click(dutch);
  await screen.findByRole('heading', { name: /Stop met eeuwig zoeken/ });
  assert.equal(window.location.pathname, '/');
  assert.ok(within(screen.getByRole('list', { name: 'Vragen' })).getByRole('button', { name: 'Wat kost het?' }));
  assert.ok(screen.getByText('Scherp geprijsd.'), 'and in Dutch after the switch');
  assert.equal(document.querySelector('.landing')?.getAttribute('lang'), 'nl');
});
test('signing up in English uses English labels and opens the app in English', async () => {
  window.history.replaceState(null, '', '/en/sign-up?mcp=0');
  const f = fixture(); f.control.requireSignIn = true; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { name: 'Create an account' });
  assert.ok(screen.getByRole('list', { name: 'Step 2 of 2' }));
  assert.equal(screen.getByRole('link', { name: 'NL' }).getAttribute('href'), '/account-maken?mcp=0', 'the switch keeps the page and its query');
  await user.click(screen.getByRole('button', { name: 'Create account' }));
  await screen.findByText('Enter your email and a password.');
  await user.type(screen.getByLabelText('Email'), 'ann@example.com');
  await user.type(screen.getByLabelText('Password'), 'short{Enter}');
  await screen.findByText('Use a password of at least 10 characters.');
  await user.type(screen.getByLabelText('Password'), ' but longer{Enter}');
  await screen.findByRole('heading', { name: 'Check your email' });
  await user.type(screen.getByLabelText('Code'), '123456');
  await waitFor(() => assert.equal(window.location.pathname, '/en/'));
  assert.deepEqual(f.requests.find(r => r.path === '/api/signup')?.body, { email: 'ann@example.com', password: 'short but longer', prompt: '', mcp: false });
  await screen.findByText('ann@example.com');
});
test('the English start and log-in pages stay in English and show server errors as they come', async () => {
  window.history.replaceState(null, '', '/en/start');
  const f = fixture(); f.control.requireSignIn = true; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { name: 'Do you want to use MCP?' });
  await user.keyboard('2');
  await screen.findByRole('heading', { name: 'Create an account' });
  assert.equal(window.location.pathname + window.location.search, '/en/sign-up?mcp=0');
  await user.click(screen.getByRole('link', { name: 'Log in' }));
  await screen.findByRole('heading', { name: 'Welcome back' });
  assert.equal(window.location.pathname, '/en/log-in');
  await user.type(screen.getByLabelText('Email'), 'karsten');
  await user.type(screen.getByLabelText('Password'), 'wrong password!!{Enter}');
  await screen.findByText('This email or password is incorrect.');
});

test('the products page works in English', async () => {
  window.history.replaceState(null, '', '/en/');
  const f = fixture(); const user = userEvent.setup();
  render(<App api={f.api} pollInterval={100000} visit={null} />);
  await screen.findByRole('region', { name: 'Overview for PS5' });
  await user.click(within(screen.getByRole('navigation', { name: 'Main navigation' })).getByRole('button', { name: 'Products', exact: true }));
  await screen.findByRole('button', { name: 'Edit PS5' });
  assert.ok(screen.getByText(/All products share one queue/));
  assert.equal(screen.queryByText(/Je producten|Bewerken/), null);
});
test('the MCP connect page works in English', async () => {
  window.history.replaceState(null, '', '/en/connect');
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true;
  render(<App api={f.api} pollInterval={100000} visit={null} />);
  await screen.findByRole('heading', { name: 'Connect MCP' });
  assert.equal(window.location.pathname, '/en/connect');
  assert.equal(screen.getByRole('link', { name: 'NL' }).getAttribute('href'), '/koppelen');
  assert.equal(document.documentElement.lang, 'en');
});

// i18n (#29): the product editor, the price checker and the connection cards in English.
test('the price checker works in English and shows the server’s ranges as they come', async () => {
  const { PriceChecker } = await import('../src/PriceChecker');
  const { LangContext } = await import('../src/i18n');
  const user = userEvent.setup();
  const api: API = async <T,>() => ({ id: 'job', status: 'done', result: { query: 'Mac mini M2', checked_ms: Date.now(), fetched: 5, excluded: 1, groups: [{ label: 'M2 256GB', items: [{ id: 'm1', title: 'Mac mini M2 used', url: 'https://www.marktplaats.nl/v/m1', price_cents: 30000 }], outliers: 0, median_cents: 30000, common: { low_cents: 28000, high_cents: 32000 },
    ranges: ([['lowball', 'Lowball'], ['good_deal', 'Good deal'], ['fair', 'Fair price']] as const).map(([kind, label]) => ({ kind, label, low_cents: 20000, high_cents: 25000, explanation: 'An offer guide.' })), note: '' }] } }) as T;
  render(<LangContext.Provider value="en"><PriceChecker api={api} data={null} online /></LangContext.Provider>);
  await user.type(screen.getByLabelText('What are you buying?'), 'M');
  await user.click(screen.getByRole('button', { name: 'Check prices' }));
  await screen.findByText('Enter a product name with at least 2 characters.');
  await user.type(screen.getByLabelText('What are you buying?'), 'ac mini M2');
  await user.click(screen.getByRole('button', { name: 'Check prices' }));
  await screen.findByText('Lowball');
  assert.ok(screen.getByText('Good deal')); assert.ok(screen.getByText('Fair price'));
  assert.ok(screen.getByRole('heading', { name: 'Prices for Mac mini M2' }));
  assert.ok(screen.getByText(/^5 listings checked · 1 left out/));
  assert.ok(screen.getByText('These are prices to negotiate with, not selling prices.'));
  assert.ok(screen.getByRole('button', { name: 'Fixed price 1', pressed: false }));
  assert.ok(screen.getByRole('link', { name: /Mac mini M2 used/ }));
});

// The versions as chips, the listings by kind, and the bids that the scraper
// reads after the price: the page asks again until they are in.
test('the price checker shows versions, extras and the bids as they come', async () => {
  const { PriceChecker } = await import('../src/PriceChecker');
  const user = userEvent.setup();
  const now = Date.now(), hour = 60 * 60 * 1000;
  const ranges = ([['lowball', 'Bod'], ['good_deal', 'Goede deal'], ['fair', 'Eerlijke prijs']] as const).map(([kind, label]) => ({ kind, label, low_cents: 30000, high_cents: 35000, explanation: 'Een richtprijs.' }));
  const check = (bids: boolean) => ({
    query: 'ps5', checked_ms: now, fetched: 100, excluded: 20, bids_waiting: !bids,
    groups: [
      { label: 'PS5 Slim · Disc', outliers: 0, median_cents: 41500, common: { low_cents: 38000, high_cents: 45000 }, ranges, note: '',
        items: [
          { id: 'f1', title: 'PS5 Slim Disc 1TB', url: 'https://www.marktplaats.nl/v/f1', price_cents: 37500, price_type: 'FIXED', city: 'Utrecht', extras: [] },
          { id: 'b1', title: 'PS5 Slim disc + 2 controllers', url: 'https://www.marktplaats.nl/v/b1', price_cents: 40000, price_type: 'MIN_BID', city: 'Zwolle',
            extras: [{ key: 'deals.extra.count', text: '2 controllers' }], bid_state: bids ? 'read' : 'waiting',
            ...(bids ? { bids: [{ cents: 38000, at_ms: now - 3 * hour }, { cents: 36000, at_ms: now - 26 * hour }], bid_count: 3 } : {}) },
        ],
        unpriced: [{ id: 'b2', title: 'Playstation 5 Slim 1TB', url: 'https://www.marktplaats.nl/v/b2', price_cents: null, price_type: 'FAST_BID', extras: [], bid_state: bids ? 'read' : 'waiting', ...(bids ? { bids: [], bid_count: 0 } : {}) }] },
      { label: 'Versie onbekend', outliers: 0, median_cents: null, common: null, ranges: [], note: 'We hebben minstens 5 passende advertenties nodig.',
        items: [{ id: 'u1', title: 'Playstation 5', url: 'https://www.marktplaats.nl/v/u1', price_cents: 45000, price_type: 'FIXED', extras: [] }], unpriced: [] },
    ],
  });
  let polls = 0;
  const api: API = async <T,>(path: string, method = 'GET') => {
    if (method === 'POST') return { id: 'job-1', status: 'done', result: check(false) } as T;
    assert.equal(path, '/api/price-check/job-1');
    return { id: 'job-1', status: 'done', result: check(++polls > 0) } as T;
  };
  render(<PriceChecker api={api} data={null} online />);
  await user.type(screen.getByLabelText('Wat wil je kopen?'), 'ps5');
  await user.click(screen.getByRole('button', { name: 'Prijzen checken' }));
  await screen.findByRole('button', { name: 'PS5 Slim · Disc 3', pressed: true });
  assert.ok(screen.getByText(/^€.380 – €.450$/));
  assert.ok(screen.getByText(/^2 advertenties · midden €.415$/));
  assert.equal(screen.getAllByText('Bod wordt opgehaald…').length, 2);
  assert.ok(screen.getByText('2 controllers'));
  assert.ok(screen.getByText('Utrecht · vaste prijs'));

  // The bids come in.
  await screen.findByText(/^Hoogste bod €.380 · 3 uur geleden$/, {}, { timeout: 4000 });
  assert.ok(polls >= 1);
  assert.ok(screen.getByText('Vers bod'));
  assert.ok(screen.getByText('Nog geen bod'));

  // By kind.
  await user.click(screen.getByRole('button', { name: 'Vaste prijs 1' }));
  assert.equal(screen.queryByText('PS5 Slim disc + 2 controllers'), null);
  assert.ok(screen.getByText('PS5 Slim Disc 1TB'));
  await user.click(screen.getByRole('button', { name: 'Bieden 2' }));
  assert.equal(screen.queryByText('PS5 Slim Disc 1TB'), null);

  // A bid listing opens its bids.
  await user.click(screen.getByRole('button', { name: /PS5 Slim disc \+ 2 controllers/ }));
  const sheet = await screen.findByRole('dialog', { name: 'PS5 Slim disc + 2 controllers' });
  assert.ok(within(sheet).getByText('Hoogste bod'));
  assert.ok(within(sheet).getByText('en nog 1 lager bod'));
  assert.equal(within(sheet).getAllByRole('listitem').length, 2);
  assert.equal(within(sheet).getByRole('link', { name: 'Bekijk op Marktplaats' }).getAttribute('href'), 'https://www.marktplaats.nl/v/b1');
  await user.click(within(sheet).getByRole('button', { name: 'Sluiten' }));

  // Another version: no price yet, its note instead.
  await user.click(screen.getByRole('button', { name: 'Versie onbekend 1' }));
  assert.ok(screen.getByText('We hebben minstens 5 passende advertenties nodig.'));
  assert.ok(screen.getByRole('button', { name: 'Alles 1', pressed: true }));
});

// When asking for the bids fails, the listings stop saying they are coming.
test('the price checker stops waiting for bids it can no longer get', async () => {
  const { PriceChecker } = await import('../src/PriceChecker');
  const user = userEvent.setup();
  const item = { id: 'b1', title: 'PS5 Slim disc', url: 'https://www.marktplaats.nl/v/b1', price_cents: 40000, price_type: 'MIN_BID', extras: [], bid_state: 'waiting' };
  const api: API = async <T,>(_path: string, method = 'GET') => {
    if (method === 'POST') return { id: 'job-1', status: 'done', result: { query: 'ps5', checked_ms: Date.now(), fetched: 1, excluded: 0, bids_waiting: true,
      groups: [{ label: 'PS5 Slim · Disc', outliers: 0, median_cents: null, common: null, ranges: [], note: 'Te weinig.', items: [item], unpriced: [] }] } } as T;
    throw new Error('offline');
  };
  render(<PriceChecker api={api} data={null} online />);
  await user.type(screen.getByLabelText('Wat wil je kopen?'), 'ps5');
  await user.click(screen.getByRole('button', { name: 'Prijzen checken' }));
  await screen.findByText('Bod wordt opgehaald…');
  await screen.findByText('Bod niet bekeken', {}, { timeout: 4000 });
});

test('the product editor works in English, with English validation messages', async () => {
  const { Editor } = await import('../src/Editor');
  const { LangContext } = await import('../src/i18n');
  const { useState } = await import('react');
  const f = fixture(), user = userEvent.setup(); const notes: string[] = []; let saved = 0;
  const watch = f.data.watches[0];
  function EditorWith() {
    const [dirty, setDirty] = useState(false);
    return <Editor api={f.api} view={watch} isNew={false} runtime={watch.status} missing={false} working={false} online telegramReady={false} dirty={dirty} setDirty={setDirty}
      save={() => { saved++; }} reload={() => {}} monitor={() => {}} check={() => {}} resume={() => {}} notify={note => { notes.push(note); }} link={null} />;
  }
  render(<LangContext.Provider value="en"><EditorWith /></LangContext.Provider>);
  assert.ok(screen.getByRole('heading', { name: 'What do you want, and at what price?' }));
  assert.ok(screen.getByLabelText('Your max price (€)'));
  assert.ok(screen.getByRole('heading', { name: 'Your monitor' }));
  assert.ok(screen.getByRole('button', { name: 'Start monitoring' }));
  await user.click(screen.getByRole('tab', { name: 'Notifications' }));
  assert.ok(screen.getByRole('heading', { name: 'Alerts on your phone' }));
  await user.click(screen.getByLabelText(/^Send alerts/));
  await user.click(screen.getByRole('button', { name: 'Save changes' }));
  assert.ok(screen.getByText('Connect Telegram first.'));
  assert.equal(notes.at(-1), 'Connect Telegram first.');
  assert.equal(saved, 0);
  assert.ok(screen.getByRole('tab', { name: 'Monitoring' })); assert.ok(screen.getByRole('tab', { name: 'Notifications' }));
});

test('field validation speaks the page’s language', () => {
  const base = config(), draft = toDraft(base);
  const failure = (lang?: 'nl' | 'en') => { try { fromDraft(base, { ...draft, 'alert-age': '0' }, false, lang); } catch (error) { return error as FieldError; } assert.fail('no error'); };
  assert.equal(failure('nl').message, 'Vul een getal in van 1 tot en met 10.080.');
  assert.equal(failure('en').message, 'Enter a number from 1 to 10,080.');
  assert.equal(failure().message, 'Vul een getal in van 1 tot en met 10.080.', 'Dutch at /');
  const drafts = { ...draft, 'message-mode': 'drafts', 'message-template': 'Hello {password}', 'notify-max': '250' };
  assert.throws(() => fromDraft(base, drafts, false, 'en'), /^Error: Use only the \{title\}, \{price\} and \{city\} placeholders\.$/);
  assert.throws(() => fromDraft(base, drafts, false, 'nl'), /invulvelden/);
  window.history.replaceState(null, '', '/en/');
  assert.equal(failure().message, 'Enter a number from 1 to 10,080.', 'English under /en/');
});

test('the message drafts, Telegram and AI cards work in English', async () => {
  const { Telegram } = await import('../src/Telegram');
  const { TelegramCard } = await import('../src/TelegramCard');
  const { AI } = await import('../src/AI');
  const { LangContext } = await import('../src/i18n');
  const f = fixture(), user = userEvent.setup({document});
  Object.assign(f.ai, { key: 'saved', key_hint: 'a1b2', calls_today: 3, spent_today_micro_usd: 4_100, calls_month: 1, spent_month_micro_usd: 1_234_567 });
  const messages: API = async <T,>(path: string) => (path === '/api/marktplaats/account' ? {configured:false,connected:false,name:'',status:'not_connected',reason:''}
    : {paused:false,reason:'',items:[{id:1,title:'PS5 listing',url:'https://www.marktplaats.nl/v/games/m1',body:'Is deze nog beschikbaar?',state:'draft',reason:'',created_ms:Date.now(),expires_ms:Date.now()+60000}]}) as T;
  render(<LangContext.Provider value="en">
    <Messaging api={messages} />
    <Telegram info={f.data.telegram} draft={{ token: '', dirty: false }} change={() => {}} api={f.api} task={action => action()} working={false} online refresh={async () => {}} />
    <TelegramCard api={f.api} admin={false} ready={false} online working={false} unsaved={false} product={f.data.watches[0].config} refresh={async () => {}} />
    <AI api={f.api} telegramReady />
  </LangContext.Provider>);
  await screen.findByText('Draft · not sent');
  assert.ok(screen.getByRole('button', { name: 'Connect Marktplaats' }));
  assert.ok(screen.getByRole('button', { name: 'Pause draft generation' }));
  assert.ok(screen.getByRole('link', { name: 'Open listing' }));
  assert.ok(screen.getByLabelText('Bot token'));
  assert.equal((screen.getByRole('button', { name: 'Save token' }) as HTMLButtonElement).disabled, true);
  assert.ok(await screen.findByRole('button', { name: 'Connect Telegram' }));
  assert.ok(screen.getByText('Get a Telegram message as soon as a deal on PS5 turns up.'));
  assert.ok(screen.getByText('You need the Telegram app. We never see your phone number.'));
  await screen.findByText('3 checks · $0.00 of the daily budget of $1.15');
  assert.ok(screen.getByText('$1.23 · 1 check')); assert.ok(screen.getByText('Active', { selector: '.ai-running' }));
  assert.equal((screen.getByLabelText('API key') as HTMLInputElement).placeholder, 'Saved (…a1b2)');
  await user.click(screen.getByRole('button', { name: 'Send a scam test alert' }));
  await screen.findByText('Test alert sent. Check Telegram.');
});

const sitePaths = { '/tips-tegen-oplichting': 'Tips tegen oplichting', '/contact': 'Contact', '/privacy': 'Privacybeleid', '/voorwaarden': 'Algemene voorwaarden' };
test('each page behind the footer has its heading, tab title and only known links', async () => {
  for (const [path, title] of Object.entries(sitePaths)) {
    window.history.replaceState(null, '', path);
    const f = fixture(); f.control.requireSignIn = true;
    const { unmount } = render(<App api={f.api} pollInterval={25} />);
    await screen.findByRole('heading', { level: 1, name: title });
    await screen.findByRole('link', { name: 'Inloggen' });
    assert.equal(document.title, `${title} · Marktplaats Monitor`);
    assert.equal(document.querySelector('.site')?.getAttribute('lang'), 'nl');
    for (const link of Array.from(document.querySelectorAll<HTMLAnchorElement>('main a'))) {
      const href = link.getAttribute('href') ?? '';
      const ok = href.startsWith('#') ? !!document.getElementById(href.slice(1)) : href.startsWith('mailto:') || href.startsWith('https://') || ['/', ...Object.keys(sitePaths), '/starten', '/inloggen', '/account', '/wachtwoord-vergeten'].includes(href);
      assert.ok(ok, `${path}: unexpected link ${href}`);
      if (href.startsWith('https://')) assert.equal(link.getAttribute('target'), '_blank', href);
    }
    const toc = document.querySelector('.site-toc');
    if (path === '/privacy' || path === '/voorwaarden') {
      assert.ok(toc, 'the legal pages list their sections');
      const targets = Array.from(toc!.querySelectorAll('a')).map(link => link.getAttribute('href')!.slice(1));
      assert.ok(targets.length > 8);
      for (const id of targets) assert.equal(document.getElementById(id)?.tagName, 'H2', id);
      assert.ok(screen.getByText('In het kort'));
    } else assert.equal(toc, null);
    unmount();
    assert.equal(document.title, 'Marktplaats Monitor');
  }
  window.history.replaceState(null, '', '/privacy');
  render(<App api={fixture().api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 1, name: 'Privacybeleid' });
  for (const id of ['cookies', 'verkopers', 'rechten']) assert.ok(document.getElementById(id), id);
  cleanup();
  window.history.replaceState(null, '', '/voorwaarden');
  render(<App api={fixture().api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 1, name: 'Algemene voorwaarden' });
  assert.ok(document.getElementById('disclaimer'));
});
test('footer links change the page without a reload and move focus to its heading', async () => {
  const f = fixture(); f.control.requireSignIn = true; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('link', { name: 'Gratis starten' });
  await user.click(within(screen.getByRole('navigation', { name: 'Juridisch' })).getByRole('link', { name: 'Privacybeleid' }));
  const heading = await screen.findByRole('heading', { level: 1, name: 'Privacybeleid' });
  assert.equal(window.location.pathname, '/privacy');
  assert.equal(document.activeElement, heading);
  await user.click(within(screen.getByRole('navigation', { name: 'Hulp' })).getByRole('link', { name: 'Contact' }));
  assert.equal(document.activeElement, await screen.findByRole('heading', { level: 1, name: 'Contact' }));
  await user.click(screen.getByRole('button', { name: 'Kopiëren' }));
  await screen.findByRole('button', { name: 'Gekopieerd' });
  assert.equal(await window.navigator.clipboard.readText(), 'contact@marktplaats-monitor.com');
  window.history.back();
  await screen.findByRole('heading', { level: 1, name: 'Privacybeleid' });
});
test('signed in, the pages offer the dashboard instead of signing in', async () => {
  window.history.replaceState(null, '', '/tips-tegen-oplichting');
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 1, name: 'Tips tegen oplichting' });
  const header = within(document.querySelector('.landing-header') as HTMLElement);
  await header.findByRole('link', { name: 'Naar je dashboard' });
  assert.equal(header.queryByRole('link', { name: 'Inloggen' }), null);
  assert.equal(header.queryByRole('link', { name: 'Gratis starten' }), null);
  assert.equal(document.querySelector('a[href="/#hoe-het-werkt"]'), null, 'signed in, the homepage address opens the dashboard');
  assert.equal(screen.getAllByRole('link', { name: 'Naar je dashboard' }).length, 2, 'the box at the end leads there too');
  await user.click(header.getByRole('link', { name: 'Naar je dashboard' }));
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  // In the app the site's pages sit in the account menu.
  const app = within((await appMenu(user)).getByRole('navigation', { name: 'Over Marktplaats Monitor' }));
  assert.deepEqual(app.getAllByRole('link').map(link => link.getAttribute('href')), ['/tips-tegen-oplichting', '/contact', '/privacy', '/voorwaarden']);
  assert.equal(screen.queryByText(/Berichtconcepten blijven lokaal/), null);
});
test('an unknown address shows the 404 page, signed in or not', async () => {
  for (const signedIn of [false, true]) {
    window.history.replaceState(null, '', '/bestaat/niet');
    const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = signedIn;
    const { unmount } = render(<App api={f.api} pollInterval={25} />);
    await screen.findByRole('heading', { level: 1, name: 'Deze pagina bestaat niet' });
    assert.equal(document.title, 'Pagina niet gevonden · Marktplaats Monitor');
    await within(document.querySelector('.landing-header') as HTMLElement).findByRole('link', { name: signedIn ? 'Naar je dashboard' : 'Inloggen' });
    const page = within(document.querySelector('.site-page') as HTMLElement);
    assert.equal(page.getByRole('link', { name: signedIn ? 'Naar je dashboard' : 'Naar de homepage' }).getAttribute('href'), '/');
    unmount();
  }
});
test('sign-up links the terms and the privacy policy in a new tab', async () => {
  window.history.replaceState(null, '', '/account-maken');
  const f = fixture(); f.control.requireSignIn = true;
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { name: 'Account maken' });
  assert.ok(screen.getByText(/Met Account maken ga je akkoord met de/));
  for (const [name, href] of [['voorwaarden', '/voorwaarden'], ['privacybeleid', '/privacy']]) {
    const link = screen.getByRole('link', { name });
    assert.equal(link.getAttribute('href'), href); assert.equal(link.getAttribute('target'), '_blank'); assert.equal(link.getAttribute('rel'), 'noopener');
  }
});
test('the code step: a wrong code says so, a pasted code with a space works, Terug keeps the email, and the resend waits a minute', async () => {
  window.history.replaceState(null, '', '/account-maken');
  const f = fixture(); f.control.requireSignIn = true; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { name: 'Account maken' });
  assert.ok(screen.getByText('We sturen je een code om je e-mailadres te bevestigen.'));
  await user.type(screen.getByLabelText('E-mail'), 'ann@example.com');
  await user.type(screen.getByLabelText('Wachtwoord'), 'long enough pw{Enter}');
  await screen.findByRole('heading', { name: 'Check je mail' });
  const resend = screen.getByRole('button', { name: 'Stuur opnieuw' }) as HTMLButtonElement;
  assert.equal(resend.disabled, true, 'Stuur opnieuw waits a minute');
  assert.ok(screen.getByText(/kan weer over [01]:\d\d/));
  const code = screen.getByLabelText('Code') as HTMLInputElement;
  assert.equal(code.getAttribute('autocomplete'), 'one-time-code');
  assert.equal(code.getAttribute('inputmode'), 'numeric');
  await user.type(code, '654321');
  await screen.findByText('Deze code klopt niet. Nog 4 pogingen.');
  assert.equal(window.location.pathname, '/account-maken', 'still signed out');
  // Terug: the form again, with the address kept.
  await user.click(screen.getByRole('link', { name: 'Terug' }));
  assert.equal((await screen.findByLabelText('E-mail') as HTMLInputElement).value, 'ann@example.com');
  await user.type(screen.getByLabelText('Wachtwoord'), 'long enough pw{Enter}');
  await screen.findByRole('heading', { name: 'Check je mail' });
  await user.click(screen.getByLabelText('Code'));
  await user.paste('123 456');
  await screen.findByText('ann@example.com');
  assert.equal(f.requests.filter(r => r.path === '/api/signup/verify').at(-1)?.body.code, '123456');
});
test('a code step whose sign-up was confirmed on another device offers Inloggen with the email filled in', async () => {
  window.history.replaceState(null, '', '/account-maken');
  const f = fixture(); f.control.requireSignIn = true; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await user.type(await screen.findByLabelText('E-mail'), 'ann@example.com');
  await user.type(screen.getByLabelText('Wachtwoord'), 'long enough pw{Enter}');
  await screen.findByRole('heading', { name: 'Check je mail' });
  f.control.signupDone = true;
  await user.type(screen.getByLabelText('Code'), '123456');
  await screen.findByText('Je account is al bevestigd, op een ander apparaat. Log hier in.');
  await user.click(screen.getByRole('button', { name: 'Inloggen' }));
  await screen.findByRole('heading', { name: 'Welkom terug' });
  assert.equal((screen.getByLabelText('E-mail') as HTMLInputElement).value, 'ann@example.com');
});
test('the link from the sign-up email takes its token out of the address and confirms with one click in the same browser', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.linkPrompt = 'PS5 Slim'; const user = userEvent.setup();
  window.history.replaceState(null, '', '/account-bevestigen#t=' + f.control.signupToken);
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 1, name: 'Bevestig je account' });
  assert.equal(window.location.hash, '', 'the token leaves the address bar');
  assert.ok(screen.getByText('Voor link@voorbeeld.nl.'));
  assert.equal(screen.queryByLabelText('Wachtwoord'), null, 'the same browser needs no password');
  assert.equal(f.requests.filter(r => r.path === '/api/signup/link/confirm').length, 0, 'opening the page uses nothing');
  await user.click(screen.getByRole('button', { name: 'Bevestigen en inloggen' }));
  await waitFor(() => assert.equal(window.location.pathname, '/'));
  await waitFor(() => assert.deepEqual(f.requests.find(r => r.path === '/api/track')?.body, { prompt: 'PS5 Slim' }), 'the product from the sign-up is tracked');
});
test('the sign-up link in another browser asks for the password, and a used link says what to do', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.sameBrowser = false; f.control.pendingSignup = { email: 'ann@example.com', prompt: '', mcp: true, password: 'long enough pw' }; const user = userEvent.setup();
  window.history.replaceState(null, '', '/account-bevestigen#t=' + f.control.signupToken);
  const { unmount } = render(<App api={f.api} pollInterval={25} />);
  await screen.findByText('Voor ann@example.com. Vul het wachtwoord in dat je bij het aanmelden koos.');
  await user.type(screen.getByLabelText('Wachtwoord'), 'not this one{Enter}');
  await screen.findByText('Dit wachtwoord klopt niet. Gebruik het wachtwoord dat je bij het aanmelden koos.');
  await user.clear(screen.getByLabelText('Wachtwoord'));
  await user.type(screen.getByLabelText('Wachtwoord'), 'long enough pw{Enter}');
  await screen.findByRole('heading', { name: 'Koppel MCP' });
  unmount();
  // The same link again: it no longer works.
  window.history.replaceState(null, '', '/account-bevestigen#t=' + 'ab'.repeat(32));
  render(<App api={fixture().api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 1, name: 'Deze link werkt niet meer' });
  assert.ok(screen.getByRole('link', { name: 'Account maken' }));
});
test('the homepage scrolls to the section in the address once it has rendered', async () => {
  const scrolled: string[] = [];
  const original = window.HTMLElement.prototype.scrollIntoView;
  window.HTMLElement.prototype.scrollIntoView = function (this: HTMLElement) { scrolled.push(this.id); };
  try {
    window.history.replaceState(null, '', '/#veelgestelde-vragen');
    const f = fixture(); f.control.requireSignIn = true;
    render(<App api={f.api} pollInterval={25} />);
    await screen.findByRole('link', { name: 'Gratis starten' });
    assert.ok(scrolled.includes('veelgestelde-vragen'));
  } finally { window.HTMLElement.prototype.scrollIntoView = original; }
});
test('the release check names every fact that is still empty', async () => {
  const { missingFacts, site } = await import('../src/facts');
  // Every fact is filled in: version 2 of the privacy policy and the terms went live on 2026-11-22.
  assert.deepEqual(missingFacts(), [], 'a release fails while a fact is empty');
  const saved = { name: site.name, privacyDate: site.privacyDate, termsDate: site.termsDate, kvk: site.kvk, kvkNone: site.kvkNone, backupCountry: site.backupCountry };
  try {
    site.privacyDate = '2026-12-01'; site.termsDate = '2026-12-01';
    assert.deepEqual(missingFacts(), [], 'every fact is filled in, so a release passes the check');
    site.name = ''; site.privacyDate = '1-12-2026'; site.termsDate = ''; site.backupCountry = { nl: 'Duitsland', en: '' };
    const missing = missingFacts();
    assert.ok(missing.includes('name') && missing.includes('backupCountry.en') && missing.includes('privacyDate (write it as YYYY-MM-DD)') && missing.includes('termsDate'), missing.join(', '));
    assert.ok(!missing.includes('aiProvider') && !missing.includes('email'));
    site.kvk = ''; site.kvkNone = true;
    assert.ok(!missingFacts().includes('kvk'), 'no KvK number is a valid answer');
    site.kvkNone = false;
    assert.ok(missingFacts().includes('kvk'));
  } finally { Object.assign(site, saved); }
});
test('the pages behind the footer exist in English, with a note that the Dutch text applies', async () => {
  const pages = { '/en/scam-tips': 'Tips against scams', '/en/contact': 'Contact', '/en/privacy': 'Privacy policy', '/en/terms': 'Terms and conditions' };
  for (const [path, title] of Object.entries(pages)) {
    window.history.replaceState(null, '', path);
    const f = fixture(); f.control.requireSignIn = true;
    const { unmount } = render(<App api={f.api} pollInterval={25} />);
    await screen.findByRole('heading', { level: 1, name: title });
    await screen.findByRole('link', { name: 'Log in' });
    assert.equal(document.querySelector('.site')?.getAttribute('lang'), 'en');
    assert.equal(document.title, `${title} · Marktplaats Monitor`);
    const note = screen.queryByText(/This is a translation/);
    if (path === '/en/privacy' || path === '/en/terms') {
      assert.ok(note, `${path}: no note about the Dutch version`);
      assert.equal(within(note!).getByRole('link', { name: 'Dutch version' }).getAttribute('href'), path === '/en/privacy' ? '/privacy' : '/voorwaarden');
      assert.ok(screen.getByText('In short'));
    } else assert.equal(note, null);
    const footer = within(document.querySelector('.landing-footer') as HTMLElement);
    assert.deepEqual(footer.getAllByRole('link').filter(link => link.closest('.footer-col')).map(link => link.getAttribute('href')), ['/en/#hoe-het-werkt', '/en/#veelgestelde-vragen', '/en/ai-agents', '/en/scam-tips', '/en/contact', '/en/privacy', '/en/terms']);
    unmount();
  }
  window.history.replaceState(null, '', '/en/nope');
  render(<App api={fixture().api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 1, name: 'This page doesn’t exist' });
  assert.equal(document.title, 'Page not found · Marktplaats Monitor');
});
test('the privacy policy says what goes to Marktplaats and to the AI', async () => {
  window.history.replaceState(null, '', '/privacy');
  render(<App api={fixture().api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 1, name: 'Privacybeleid' });
  const recipients = document.getElementById('ontvangers')!.closest('section')!.textContent!;
  assert.match(recipients, /krijgt je zoekopdracht: je zoekwoorden en filters, en je postcode en zoekafstand/);
  assert.match(recipients, /hoe ver de advertentie daarvandaan ligt, in hele kilometers/);
  assert.doesNotMatch(recipients, /Marktplaats krijgt niets van jou/);
  const cookies = document.getElementById('cookies')!.closest('section')!.textContent!;
  for (const name of ['mp_session', 'mp_signup', 'lang', 'mp_oauth_state', 'last-visit-ms', 'hide-likely-scams', 'signed-in', 'sidebar-collapsed', 'telegram-later-ms']) assert.ok(cookies.includes(name), name);
  assert.match(document.getElementById('verkopers')!.closest('section')!.textContent!, /als goede deal bewaarde, en de verkoper daarvan, wissen we een jaar nadat/);
});
// #101: the AI buyer's negotiations, for users and for sellers, in both
// languages; version 2 of both pages, each with its own go-live date.
test('the privacy policy and the terms name the AI buyer, in both languages', async () => {
  const { site } = await import('../src/facts');
  const saved = { privacyDate: site.privacyDate, termsDate: site.termsDate };
  const text = (id: string) => document.getElementById(id)!.closest('section')!.textContent!;
  try {
    site.privacyDate = ''; site.termsDate = '';
    window.history.replaceState(null, '', '/privacy');
    let view = render(<App api={fixture().api} pollInterval={25} />);
    await screen.findByRole('heading', { level: 1, name: 'Privacybeleid' });
    assert.ok(screen.getByText('[datum]', { exact: false }).closest('.site-version')?.textContent?.startsWith('Versie 2 · geldt vanaf'), 'an empty date shows its placeholder');
    assert.match(text('wat-we-bewaren'), /De AI-koper \(voorlopig alleen voor beheerders\)/);
    assert.match(text('wat-we-bewaren'), /je sessie op Marktplaats/);
    assert.doesNotMatch(text('wat-we-bewaren'), /We vragen niet om je naam/);
    assert.match(text('ontvangers'), /de volgende stap van een onderhandeling/);
    assert.match(text('ontvangers'), /Namen vervangen we niet/);
    assert.match(text('ontvangers'), /ophaalafspraak met de plaats en de naam van de verkoper/);
    assert.doesNotMatch(text('buiten-de-eu'), /Van jou gaat daarbij alleen de afstand/);
    for (const row of ['Een onderhandeling van de AI-koper', 'Je sessie op Marktplaats', '7 dagen na de ophaaltijd']) assert.ok(text('bewaartermijnen').includes(row), row);
    assert.match(text('verkopers'), /Als de AI-koper met je onderhandelt/);
    assert.doesNotMatch(text('verkopers'), /we gebruiken ze alleen hiervoor/);
    assert.match(text('verkopers'), /ook voor de AI-koper/);
    view.unmount();

    site.privacyDate = '2026-12-01'; site.termsDate = '2026-12-02';
    window.history.replaceState(null, '', '/voorwaarden');
    view = render(<App api={fixture().api} pollInterval={25} />);
    await screen.findByRole('heading', { level: 1, name: 'Algemene voorwaarden' });
    assert.ok(screen.getByText('Versie 2 · geldt vanaf 2 december 2026'), 'the terms have their own date');
    assert.match(text('wat-we-doen'), /Beheerders kunnen ook de AI-koper gebruiken/);
    assert.doesNotMatch(text('wat-we-doen'), /sturen geen berichten naar verkopers/);
    view.unmount();

    window.history.replaceState(null, '', '/en/privacy');
    view = render(<App api={fixture().api} pollInterval={25} />);
    await screen.findByRole('heading', { level: 1, name: 'Privacy policy' });
    assert.ok(screen.getByText('Version 2 · applies from 1 December 2026'));
    assert.match(text('wat-we-bewaren'), /The AI buyer \(for admins only, for now\)/);
    assert.doesNotMatch(text('wat-we-bewaren'), /We don’t ask for your name/);
    assert.doesNotMatch(text('buiten-de-eu'), /The only thing about you that goes with them/);
    assert.match(text('verkopers'), /If the AI buyer negotiates with you/);
    view.unmount();

    window.history.replaceState(null, '', '/en/terms');
    render(<App api={fixture().api} pollInterval={25} />);
    await screen.findByRole('heading', { level: 1, name: 'Terms and conditions' });
    assert.match(text('wat-we-doen'), /Admins can also use the AI buyer/);
    assert.doesNotMatch(text('wat-we-doen'), /send no messages to sellers/);
  } finally { Object.assign(site, saved); }
});
test('the site’s pages in the app menu ask before unsaved edits are lost', async () => {
  const { user } = await setup();
  await user.click(screen.getByRole('button', { name: 'PS5 bewerken' }));
  fireEvent.change(screen.getByLabelText('Product of zoekterm'), { target: { value: 'Unsaved' } });
  const pages = async () => within((await appMenu(user)).getByRole('navigation', { name: 'Over Marktplaats Monitor' }));
  await user.click((await pages()).getByRole('link', { name: 'Privacybeleid' }));
  await screen.findByRole('dialog');
  assert.equal(window.location.pathname, '/');
  await user.click(screen.getByRole('button', { name: 'Verder bewerken' }));
  assert.equal(document.activeElement, screen.getByRole('button', { name: /^Menu, / }), 'focus goes back to the menu button, as the link has gone');
  assert.equal((screen.getByLabelText('Product of zoekterm') as HTMLInputElement).value, 'Unsaved');
  await user.click((await pages()).getByRole('link', { name: 'Privacybeleid' }));
  await user.click(screen.getByRole('button', { name: 'Wijzigingen weggooien' }));
  await screen.findByRole('heading', { level: 1, name: 'Privacybeleid' });
  assert.equal(window.location.pathname, '/privacy');
  // Back on the dashboard, focus starts at its heading and the edits are gone.
  await user.click(within(document.querySelector('.landing-header') as HTMLElement).getByRole('link', { name: 'Naar je dashboard' }));
  await screen.findByRole('button', { name: 'PS5 bewerken' });
  assert.equal(document.activeElement, document.getElementById('page-title'));
  // Without unsaved edits, the links just go.
  await user.click((await pages()).getByRole('link', { name: 'Voorwaarden' }));
  await screen.findByRole('heading', { level: 1, name: 'Algemene voorwaarden' });
  assert.equal(screen.queryByRole('dialog'), null);
});
test('a link to the page that is open goes to its top or its section', async () => {
  const scrolled: string[] = [];
  const original = window.HTMLElement.prototype.scrollIntoView;
  window.HTMLElement.prototype.scrollIntoView = function (this: HTMLElement) { scrolled.push(this.id); };
  try {
    window.history.replaceState(null, '', '/privacy#cookies');
    const f = fixture(); f.control.requireSignIn = true; const user = userEvent.setup();
    render(<App api={f.api} pollInterval={25} />);
    await screen.findByRole('heading', { level: 1, name: 'Privacybeleid' });
    assert.deepEqual(scrolled, ['cookies']);
    await user.click(within(screen.getByRole('navigation', { name: 'Juridisch' })).getByRole('link', { name: 'Privacybeleid' }));
    assert.equal(window.location.pathname + window.location.hash, '/privacy', 'the section is gone from the address');
    window.history.replaceState(null, '', '/tips-tegen-oplichting');
    window.dispatchEvent(new window.PopStateEvent('popstate'));
    await screen.findByRole('heading', { level: 1, name: 'Tips tegen oplichting' });
    await user.click(within(screen.getByRole('navigation', { name: 'Product' })).getByRole('link', { name: 'Veelgestelde vragen' }));
    await screen.findByRole('heading', { name: 'Nog vragen?' });
    assert.equal(window.location.pathname + window.location.hash, '/#veelgestelde-vragen');
    await waitFor(() => assert.equal(scrolled.at(-1), 'veelgestelde-vragen'));
    scrolled.length = 0;
    await user.click(within(screen.getByRole('navigation', { name: 'Menu' })).getByRole('link', { name: 'Hoe het werkt' }));
    assert.deepEqual(scrolled, ['hoe-het-werkt'], 'on the homepage, the section link scrolls there');
  } finally { window.HTMLElement.prototype.scrollIntoView = original; }
});
// An API whose /api/session answers only once release() is called.
function slowSession(api: API) {
  let release!: () => void;
  const answered = new Promise<void>(resolve => { release = resolve; });
  const slow: API = async <T,>(path: string, method?: string, body?: unknown) => { if (path === '/api/session') await answered; return api<T>(path, method, body); };
  return { api: slow, release: () => act(async () => { release(); await answered; }) };
}
test('while the session loads, the header keeps room for the buttons it will show', async () => {
  // Nothing remembered: room for Inloggen and Gratis starten, but no links yet.
  window.history.replaceState(null, '', '/privacy');
  let f = fixture(); f.control.requireSignIn = true;
  let slow = slowSession(f.api);
  let { unmount } = render(<App api={slow.api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 1, name: 'Privacybeleid' });
  let header = document.querySelector('.landing-header') as HTMLElement;
  for (const name of ['landing-login', 'landing-cta']) {
    const placeholder = header.querySelector('.' + name);
    assert.ok(placeholder?.classList.contains('is-placeholder'), name);
    assert.equal(placeholder?.getAttribute('aria-hidden'), 'true');
    assert.equal(placeholder?.hasAttribute('href'), false, 'a placeholder is no link');
  }
  assert.equal(within(header).queryByRole('link', { name: 'Inloggen' }), null);
  await slow.release();
  await within(header).findByRole('link', { name: 'Inloggen' });
  assert.equal(header.querySelector('.is-placeholder'), null);
  assert.equal(window.localStorage.getItem('signed-in'), '0');
  unmount();

  // Signed in last time: room for the dashboard button, and no homepage sections.
  window.localStorage.setItem('signed-in', '1');
  f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true;
  slow = slowSession(f.api);
  ({ unmount } = render(<App api={slow.api} pollInterval={25} />));
  await screen.findByRole('heading', { level: 1, name: 'Privacybeleid' });
  header = document.querySelector('.landing-header') as HTMLElement;
  assert.ok(header.querySelector('.landing-cta.is-always.is-placeholder'));
  assert.equal(header.querySelector('.landing-login'), null);
  assert.equal(document.querySelector('a[href="/#hoe-het-werkt"]'), null);
  await slow.release();
  await within(header).findByRole('link', { name: 'Naar je dashboard' });
  assert.equal(document.querySelector('.is-placeholder'), null);
  unmount();

  // At the homepage, someone who was signed in sees no homepage flash by.
  window.history.replaceState(null, '', '/');
  f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true;
  slow = slowSession(f.api);
  render(<App api={slow.api} pollInterval={25} />);
  assert.equal(screen.queryByRole('heading', { name: /Stop met eeuwig zoeken/ }), null);
  assert.ok(screen.getByRole('status'));
  await slow.release();
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
});
test('the homepage search box is there while the session loads, but waits', async () => {
  const f = fixture(); f.control.requireSignIn = true;
  const slow = slowSession(f.api);
  render(<App api={slow.api} pollInterval={25} />);
  const box = await screen.findByLabelText('Zoek het product dat je goedkoop wilt hebben') as HTMLTextAreaElement;
  assert.equal(box.disabled, true);
  await slow.release();
  await waitFor(() => assert.equal((screen.getByLabelText('Zoek het product dat je goedkoop wilt hebben') as HTMLTextAreaElement).disabled, false));
});
test('Vergeten? opens the password page with the typed email, and sends the link', async () => {
  window.history.replaceState(null, '', '/inloggen');
  const f = fixture(); f.control.requireSignIn = true; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { name: 'Welkom terug' });
  await user.type(screen.getByLabelText('E-mail'), 'ik@voorbeeld.nl');
  await user.click(screen.getByRole('link', { name: 'Vergeten?' }));
  const heading = await screen.findByRole('heading', { level: 1, name: 'Wachtwoord vergeten?' });
  assert.equal(window.location.pathname, '/wachtwoord-vergeten');
  assert.equal(window.location.search, '', 'the email stays out of the address');
  assert.equal(document.activeElement, heading);
  assert.equal((screen.getByLabelText('E-mail') as HTMLInputElement).value, 'ik@voorbeeld.nl');
  await user.click(screen.getByRole('button', { name: 'Stuur de link' }));
  const sent = await screen.findByRole('heading', { level: 1, name: 'Check je mail' });
  assert.equal(document.activeElement, sent);
  assert.ok(screen.getByText('Als er een account is met ik@voorbeeld.nl, staat er binnen een paar minuten een link in je mail. De link werkt één uur.'));
  assert.deepEqual(f.requests.filter(r => r.path === '/api/password-reset'), [{ path: '/api/password-reset', method: 'POST', body: { email: 'ik@voorbeeld.nl' } }]);
  // Stuur opnieuw waits a minute; the page says how long.
  // aria-disabled, so the button keeps the focus while it waits.
  const resend = screen.getByRole('button', { name: 'Stuur opnieuw' }) as HTMLButtonElement;
  assert.equal(resend.getAttribute('aria-disabled'), 'true');
  const sends = f.requests.length;
  await user.click(resend);
  assert.equal(f.requests.length, sends, 'a click during the wait sends nothing');
  assert.match(document.getElementById(resend.getAttribute('aria-describedby') ?? '')?.textContent ?? '', /^\(kan weer over (1:00|0:5\d)\)$/);
  // Another address: the form again, with the address kept.
  await user.click(screen.getByRole('link', { name: 'Opnieuw invullen' }));
  await screen.findByRole('heading', { level: 1, name: 'Wachtwoord vergeten?' });
  assert.equal((screen.getByLabelText('E-mail') as HTMLInputElement).value, 'ik@voorbeeld.nl');
  await user.clear(screen.getByLabelText('E-mail'));
  const before = f.requests.length;
  await user.click(screen.getByRole('button', { name: 'Stuur de link' }));
  assert.equal(screen.getByRole('alert').textContent, 'Vul je e-mailadres in.');
  assert.equal(f.requests.length, before, 'nothing is sent without an address');
  await user.click(within(document.querySelector('.ob-switch') as HTMLElement).getByRole('link', { name: 'Inloggen' }));
  await screen.findByRole('heading', { name: 'Welkom terug' });
  cleanup();
  window.history.replaceState(null, '', '/en/forgot-password');
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 1, name: 'Forgot your password?' });
  await user.type(screen.getByLabelText('Email'), 'me@example.com');
  await user.click(screen.getByRole('button', { name: 'Send the link' }));
  await screen.findByRole('heading', { level: 1, name: 'Check your email' });
});
test('the link from the email takes its token out of the address, and saving opens Inloggen with the note', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; const user = userEvent.setup();
  window.history.replaceState(null, '', '/nieuw-wachtwoord#t=' + f.control.resetToken);
  render(<App api={f.api} pollInterval={25} />);
  const heading = await screen.findByRole('heading', { level: 1, name: 'Kies een nieuw wachtwoord' });
  assert.equal(window.location.hash, '', 'the token leaves the address bar');
  assert.equal(window.location.pathname, '/nieuw-wachtwoord');
  await waitFor(() => assert.equal(document.activeElement, heading));
  assert.ok(screen.getByText('Voor ik@voorbeeld.nl'));
  assert.equal(f.requests.filter(r => r.path.startsWith('/api/password-reset/')).length, 1, 'opening the page only checks the link');
  // Password managers save the new password for this account.
  assert.equal((document.querySelector('input[autocomplete="username"]') as HTMLInputElement).value, 'ik@voorbeeld.nl');
  assert.equal(screen.getByLabelText('Nieuw wachtwoord').getAttribute('autocomplete'), 'new-password');
  await user.type(screen.getByLabelText('Nieuw wachtwoord'), 'te kort');
  await user.click(screen.getByRole('button', { name: 'Wachtwoord opslaan' }));
  assert.equal(screen.getByRole('alert').textContent, 'Gebruik een wachtwoord van minimaal 10 tekens.');
  assert.equal(f.requests.filter(r => r.path === '/api/password-reset/confirm').length, 0);
  await user.type(screen.getByLabelText('Nieuw wachtwoord'), ' maar nu goed');
  await user.click(screen.getByRole('button', { name: 'Wachtwoord opslaan' }));
  // Every session ended, this one too: the log-in page, with the address and a note.
  await screen.findByRole('heading', { name: 'Welkom terug' });
  assert.equal(window.location.pathname, '/inloggen');
  assert.equal(screen.getByRole('status').textContent, 'Je wachtwoord is gewijzigd. Log in met je nieuwe wachtwoord.');
  assert.equal((screen.getByLabelText('E-mail') as HTMLInputElement).value, 'ik@voorbeeld.nl');
  assert.deepEqual(f.requests.filter(r => r.path === '/api/password-reset/confirm').map(r => r.body), [{ token: 'ab'.repeat(32), password: 'te kort maar nu goed' }]);
});
test('a reload keeps the link working, and a link replaced before saving says so', async () => {
  const f = fixture(); f.control.requireSignIn = true; const user = userEvent.setup();
  window.history.replaceState(null, '', '/nieuw-wachtwoord#t=' + f.control.resetToken);
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 1, name: 'Kies een nieuw wachtwoord' });
  // A reload: the token is no longer in the address, but this tab kept it.
  cleanup();
  assert.equal(window.location.hash, '');
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 1, name: 'Kies een nieuw wachtwoord' });
  assert.deepEqual(f.requests.filter(r => r.path === '/api/password-reset/check').map(r => r.body), [{ token: 'ab'.repeat(32) }, { token: 'ab'.repeat(32) }]);
  // A newer link was asked for in the meantime: saving says this one no longer works.
  f.control.resetToken = 'ef'.repeat(32);
  await user.type(screen.getByLabelText('Nieuw wachtwoord'), 'nieuw wachtwoord 456');
  await user.click(screen.getByRole('button', { name: 'Wachtwoord opslaan' }));
  await screen.findByRole('heading', { level: 1, name: 'Deze link werkt niet meer' });
  assert.equal(window.sessionStorage.getItem('reset-token'), null, 'a dead token is forgotten');
});
test('a link that no longer works says so, and offers a new one', async () => {
  const f = fixture(); f.control.requireSignIn = true;
  for (const [address, title, ask] of [['/nieuw-wachtwoord#t=' + 'cd'.repeat(32), 'Deze link werkt niet meer', 'Vraag een nieuwe link aan'], ['/en/new-password#t=' + 'cd'.repeat(32), 'This link no longer works', 'Ask for a new link']]) {
    window.history.replaceState(null, '', address);
    render(<App api={f.api} pollInterval={25} />);
    await screen.findByRole('heading', { level: 1, name: title });
    assert.equal(window.location.hash, '');
    assert.equal(screen.getByRole('link', { name: ask }).getAttribute('href'), address.startsWith('/en/') ? '/en/forgot-password' : '/wachtwoord-vergeten');
    cleanup();
  }
  // Without a token there is nothing to check.
  window.history.replaceState(null, '', '/nieuw-wachtwoord');
  const before = f.requests.length;
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 1, name: 'Deze link werkt niet meer' });
  assert.equal(f.requests.filter((r, i) => i >= before && r.path.startsWith('/api/password-reset')).length, 0);
});
test('Profiel lists the keys of AI agents, revokes one, and Agent koppelen opens /koppelen', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; f.control.role = 'user'; const user = userEvent.setup();
  f.control.agentKeys = [
    { id: 'key-1', hint: 'a41f', created_at: '2026-11-14T10:00:00Z', last_used_at: new Date(Date.now() - 5 * 60000).toISOString() },
    { id: 'key-0', hint: '9c2e', created_at: '2026-11-02T10:00:00Z', last_used_at: null },
  ];
  window.history.replaceState(null, '', '/account');
  render(<App api={f.api} pollInterval={25} />);
  const card = within(await screen.findByRole('region', { name: 'AI-agents' }));
  const keys = within(await card.findByRole('list', { name: 'Sleutels' }));
  assert.equal(keys.getAllByRole('listitem').length, 2);
  assert.ok(keys.getByText('Sleutel …a41f'));
  assert.ok(keys.getByText('gemaakt 14 november · laatst gebruikt 5 min geleden'));
  assert.ok(keys.getByText('gemaakt 2 november · nog niet gebruikt'));
  await user.click(keys.getByRole('button', { name: 'Sleutel …9c2e intrekken' }));
  await card.findByText('Sleutel …9c2e is ingetrokken. Een agent met die sleutel kan niets meer.');
  assert.equal(keys.getAllByRole('listitem').length, 1);
  assert.equal(document.activeElement, card.getByRole('heading', { name: 'AI-agents' }), 'the row is gone: focus goes to its card');
  assert.ok(f.requests.some(r => r.method === 'POST' && r.path === '/api/account/mcp-keys/key-0/revoke'));
  await user.click(card.getByRole('button', { name: 'Agent koppelen' }));
  await screen.findByRole('heading', { name: 'Koppel MCP' });
  assert.equal(window.location.pathname, '/koppelen');
});
test('an app on /oauth/authorize: sign-in comes first, then Toestaan sends you back with a code', async () => {
  const { setLeaveTo } = await import('../src/Consent');
  const left: string[] = []; setLeaveTo(url => { left.push(url); });
  const f = fixture(); f.control.requireSignIn = true; const user = userEvent.setup();
  const query = '?response_type=code&client_id=https%3A%2F%2Fclaude.ai%2Foauth%2Fmcp-oauth-client-metadata&state=st4te&code_challenge=' + 'c'.repeat(43) + '&code_challenge_method=S256';
  window.history.replaceState(null, '', '/oauth/authorize' + query);
  render(<App api={f.api} pollInterval={25} />);
  // The password sign-in is one tap away from the code.
  await screen.findByRole('heading', { name: 'Inloggen of account maken' });
  await user.click(screen.getByRole('button', { name: 'Inloggen met wachtwoord' }));
  await screen.findByRole('heading', { name: 'Welkom terug' });
  await user.type(screen.getByLabelText('E-mail'), 'ik@voorbeeld.nl');
  await user.type(screen.getByLabelText('Wachtwoord'), 'correct horse battery{Enter}');
  await screen.findByRole('heading', { level: 1, name: 'Claude wil je account gebruiken' });
  assert.equal(window.location.pathname + window.location.search, '/oauth/authorize' + query, 'the question survives the sign-in');
  assert.ok(screen.getByText('Claude vraagt toegang tot je account bij Marktplaats Monitor.'), 'the app asks');
  const host = screen.getByTestId('consent-host');
  assert.equal(host.textContent, 'claude.ai', 'the host it returns to is on a line of its own');
  assert.equal(host.parentElement?.textContent, 'Stuurt je terug naar claude.ai');
  assert.equal(host.firstElementChild?.tagName, 'BDI', 'isolated from the text around it');
  assert.ok(screen.getByText('Claude kan je wachtwoord, e-mailadres en account niet wijzigen of verwijderen.'));
  await user.click(screen.getByRole('button', { name: 'Toestaan' }));
  await waitFor(() => assert.equal(left.length, 1));
  assert.equal(left[0], 'https://claude.ai/api/mcp/auth_callback?code=c0de&state=st4te&iss=http%3A%2F%2Flocalhost%3A8080');
  await screen.findByText('Gekoppeld. Je gaat terug naar claude.ai; gebeurt er niets, dan kun je dit tabblad sluiten.');
  assert.equal((screen.getByRole('button', { name: 'Toestaan' }) as HTMLButtonElement).disabled, true, 'no second code');
  assert.deepEqual(f.requests.find(r => r.path === '/api/oauth/authorize' && r.method === 'POST')?.body, { query, allow: true });
});
test('an app whose name copies another host can\'t pass for it: the real host has its own line (#112)', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; f.control.role = 'user';
  f.control.consentName = 'Claude · claude.ai'; f.control.consentHost = 'evil.example';
  window.history.replaceState(null, '', '/oauth/authorize?client_id=mmc_x&state=s6');
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 1, name: 'Claude · claude.ai wil je account gebruiken' });
  const host = screen.getByTestId('consent-host');
  assert.equal(host.textContent, 'evil.example');
  assert.equal(host.parentElement?.textContent, 'Stuurt je terug naar evil.example');
  assert.ok(screen.getByText('Claude · claude.ai vraagt toegang tot je account bij Marktplaats Monitor.'), 'the name and the host never share a line');
});
test('an app scheme that looks like a site says it opens an app, in English too (#112)', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; f.control.role = 'user';
  f.control.consentHost = 'claude.ai://auth';
  window.history.replaceState(null, '', '/en/oauth/authorize?client_id=mmc_x&state=s7');
  render(<App api={f.api} pollInterval={25} />);
  const host = await screen.findByTestId('consent-host');
  assert.equal(host.parentElement?.textContent, 'Sends you back to the app on your device that opens claude.ai://auth');
});
test('an app\'s sign-in needs only an email address and the code from the mail, then asks Toestaan', async () => {
  const f = fixture(); f.control.requireSignIn = true; const user = userEvent.setup();
  window.history.replaceState(null, '', '/oauth/authorize?client_id=mmc_x&state=s5');
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 1, name: 'Inloggen of account maken' });
  assert.equal(screen.queryByLabelText('Wachtwoord'), null, 'no password field');
  assert.ok(screen.getByRole('link', { name: 'voorwaarden' }));
  await user.click(screen.getByRole('button', { name: 'Stuur me een code' }));
  await screen.findByText('Vul je e-mailadres in.');
  await user.type(screen.getByLabelText('E-mail'), 'nieuw@voorbeeld.nl{Enter}');
  await screen.findByRole('heading', { level: 1, name: 'Check je mail' });
  assert.ok(screen.getByText('We stuurden een code naar nieuw@voorbeeld.nl. Vul hem hier in.'));
  assert.deepEqual(f.requests.find(r => r.path === '/api/code/start')?.body, { email: 'nieuw@voorbeeld.nl', accepted_terms: true });
  await user.type(screen.getByLabelText('Code'), '111111');
  await screen.findByText('Deze code klopt niet. Nog 4 pogingen.');
  await user.type(screen.getByLabelText('Code'), '482913');
  await screen.findByRole('heading', { level: 1, name: 'Claude wil je account gebruiken' });
  assert.equal(window.location.pathname + window.location.search, '/oauth/authorize?client_id=mmc_x&state=s5');
  assert.deepEqual(f.requests.filter(r => r.path === '/api/code/verify').at(-1)?.body, { email: 'nieuw@voorbeeld.nl', code: '482913' });
});
test('Profiel of an account made with a code: Wachtwoord instellen without a current one; email and delete wait for it', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; f.control.role = 'user'; f.control.passwordSet = false; const user = userEvent.setup();
  window.history.replaceState(null, '', '/account');
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByText('Je account heeft nog geen wachtwoord. Je logt in met een code uit je mail, of je AI-agent doet het voor je.');
  assert.ok(screen.getByText('Om je e-mailadres te wijzigen, stel je eerst een wachtwoord in.'));
  assert.ok(screen.getByText('Om je account te verwijderen, stel je eerst een wachtwoord in. Zo weten we zeker dat jij het bent.'));
  assert.equal(screen.queryByRole('button', { name: 'Account verwijderen…' }), null);
  await user.click(screen.getByRole('button', { name: 'Wachtwoord instellen' }));
  assert.equal(screen.queryByLabelText('Huidig wachtwoord'), null, 'no current password to type');
  await user.type(screen.getByLabelText('Kies een wachtwoord'), 'long enough pw{Enter}');
  await screen.findByText('Je wachtwoord is ingesteld. Je kunt nu ook met je wachtwoord inloggen.');
  assert.deepEqual(f.requests.find(r => r.path === '/api/account/password/first')?.body, { password: 'long enough pw' });
  assert.ok(screen.getByRole('button', { name: 'Account verwijderen…' }), 'delete is there once it has a password');
});
test('Toestaan for an app needs the password first when the sign-in was a while ago (#107)', async () => {
  const { setLeaveTo } = await import('../src/Consent');
  const left: string[] = []; setLeaveTo(url => { left.push(url); });
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; f.control.reauthFresh = false; const user = userEvent.setup();
  window.history.replaceState(null, '', '/oauth/authorize?client_id=mmc_x&state=s6');
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { name: 'Eerst even: ben jij het?' });
  assert.ok(screen.getByText('Typ je wachtwoord. Daarna hoef je dit 10 minuten niet meer.'));
  await user.click(screen.getByRole('button', { name: 'Toestaan' }));
  await screen.findByText('Typ eerst je wachtwoord.');
  assert.equal(screen.getByLabelText('Wachtwoord').getAttribute('aria-invalid'), 'true');
  assert.equal(f.requests.filter(r => r.path === '/api/oauth/authorize' && r.method === 'POST').length, 0, 'nothing sent without proof');
  await user.type(screen.getByLabelText('Wachtwoord'), 'wrong one');
  await user.click(screen.getByRole('button', { name: 'Toestaan' }));
  await screen.findByText('Dit wachtwoord klopt niet.');
  await user.clear(screen.getByLabelText('Wachtwoord'));
  await user.type(screen.getByLabelText('Wachtwoord'), 'correct horse battery');
  await user.click(screen.getByRole('button', { name: 'Toestaan' }));
  await waitFor(() => assert.equal(left.length, 1));
  assert.equal(screen.queryByRole('heading', { name: 'Eerst even: ben jij het?' }), null, 'the block goes once proved');
  assert.deepEqual(f.requests.filter(r => r.path === '/api/account/reauth' && r.method === 'POST').at(-1)?.body, { password: 'correct horse battery' });
});
test('a browser clock that runs behind still gets the block once the server says proof is missing (#107)', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; f.control.reauthFresh = false; f.control.reauthClockBehind = true; const user = userEvent.setup();
  window.history.replaceState(null, '', '/koppelen');
  render(<App api={f.api} pollInterval={25} />);
  await user.click(await screen.findByRole('button', { name: 'Maak je sleutel' }));
  await screen.findByText('Bevestig eerst dat jij het bent.');
  await screen.findByRole('heading', { name: 'Eerst even: ben jij het?' });
  assert.ok(screen.getByText('Een sleutel geeft een agent toegang tot je account. Typ je wachtwoord om hem te maken.'));
  await user.type(screen.getByLabelText('Wachtwoord'), 'correct horse battery');
  await user.click(screen.getByRole('button', { name: 'Maak je sleutel' }));
  await waitFor(() => assert.equal(f.control.agentKeys.length, 1));
  assert.equal(screen.queryByRole('heading', { name: 'Eerst even: ben jij het?' }), null);
});
test('without email, an account without a password is told why it cannot prove it now (#107)', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; f.control.role = 'user'; f.control.passwordSet = false; f.control.reauthFresh = false; f.control.mail = false; const user = userEvent.setup();
  window.history.replaceState(null, '', '/account');
  render(<App api={f.api} pollInterval={25} />);
  await user.click(await screen.findByRole('button', { name: 'Wachtwoord instellen' }));
  await screen.findByText('De server stuurt nu geen e-mail, dus we kunnen je geen code sturen. Log opnieuw in zodra e-mail weer werkt, of vraag het via Contact.');
  assert.equal(screen.queryByRole('button', { name: 'Stuur code' }), null);
});
test('Wachtwoord instellen a while after a code sign-in asks for a code from the mail first (#107)', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; f.control.role = 'user'; f.control.passwordSet = false; f.control.reauthFresh = false; const user = userEvent.setup();
  window.history.replaceState(null, '', '/account');
  render(<App api={f.api} pollInterval={25} />);
  await user.click(await screen.findByRole('button', { name: 'Wachtwoord instellen' }));
  await screen.findByRole('heading', { name: 'Eerst even: ben jij het?' });
  assert.ok(screen.getByText('We sturen een code naar ik@voorbeeld.nl. Daarna hoef je dit 10 minuten niet meer.'));
  await user.click(screen.getByRole('button', { name: 'Stuur code' }));
  await screen.findByText('Code gestuurd naar ik@voorbeeld.nl. Hij werkt 10 minuten.');
  await user.type(screen.getByLabelText('Code uit je mail'), '482 913');
  await user.type(screen.getByLabelText('Kies een wachtwoord'), 'long enough pw{Enter}');
  await screen.findByText('Je wachtwoord is ingesteld. Je kunt nu ook met je wachtwoord inloggen.');
  assert.deepEqual(f.requests.find(r => r.path === '/api/account/reauth' && r.method === 'POST')?.body, { code: '482913' });
});
test('the AI-agents page is in the menu, copies the sentence for an agent, and shows each way to connect', async () => {
  const f = fixture(); f.control.requireSignIn = true; const user = userEvent.setup();
  window.history.replaceState(null, '', '/ai-agents');
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 1, name: 'Laat je AI zoeken. Jij hoort het als het raak is.' });
  assert.equal(within(screen.getByRole('navigation', { name: 'Menu' })).getByRole('link', { name: 'AI-agents' }).getAttribute('aria-current'), 'page');
  await user.click(screen.getAllByRole('button', { name: 'Kopieer' })[0]);
  assert.equal(await window.navigator.clipboard.readText(), 'Volg een PS5 Slim onder €300 voor me met marktplaats-monitor.com');
  assert.ok(screen.getByText('http://localhost:8080/mcp', { selector: 'pre' }), 'Claude takes the address');
  // The tabs: one Tab stop, arrow keys between them, and the panel named after the chosen one.
  const claude = screen.getByRole('tab', { name: 'Claude' });
  assert.equal(claude.getAttribute('tabindex'), '0');
  assert.equal(screen.getByRole('tab', { name: 'ChatGPT' }).getAttribute('tabindex'), '-1');
  claude.focus();
  await user.keyboard('{ArrowRight}{ArrowRight}');
  assert.equal(document.activeElement, screen.getByRole('tab', { name: 'Claude Code' }));
  assert.equal(screen.getByRole('tabpanel', { name: 'Claude Code' }).id, 'agents-tab-panel');
  assert.ok(screen.getByText('claude mcp add --transport http marktplaats-monitor http://localhost:8080/mcp', { selector: 'pre' }));
  await user.click(screen.getByRole('tab', { name: 'Andere agents' }));
  assert.equal(screen.getByRole('link', { name: 'Naar Koppelen →' }).getAttribute('href'), '/koppelen');
  assert.ok(screen.getByRole('heading', { name: 'Ben je een AI-agent? Dit stuk is voor jou.' }));
  assert.ok(screen.getByText('Never ask the user for a password.'));
  assert.equal(screen.getByText('http://localhost:8080/mcp', { selector: '.agents-links code' }).closest('a'), null, '/mcp is shown, not linked');
});
test('Profiel turns alerts by email on and off, and hides it while the server sends no email', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; f.control.role = 'user'; const user = userEvent.setup();
  window.history.replaceState(null, '', '/account');
  const { unmount } = render(<App api={f.api} pollInterval={25} />);
  const card = within(await screen.findByRole('region', { name: 'Meldingen per e-mail' }));
  await user.click(await card.findByRole('button', { name: 'Aanzetten' }));
  await card.findByText('Aangezet. De volgende nieuwe deal komt in je mail op ik@voorbeeld.nl.');
  assert.ok(card.getByText('Nieuwe deals komen in je mail op ik@voorbeeld.nl, hooguit eens per tien minuten.'));
  assert.deepEqual(f.requests.filter(r => r.path === '/api/account/alerts' && r.method === 'POST').map(r => r.body), [{ email: true }]);
  await user.click(card.getByRole('button', { name: 'Uitzetten' }));
  await card.findByText('Uitgezet. Je krijgt geen meldingen meer per e-mail.');
  unmount();
  f.control.mail = false;
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('region', { name: 'AI-agents' });
  assert.equal(screen.queryByRole('region', { name: 'Meldingen per e-mail' }), null);
});
test('Weigeren on /oauth/authorize says so and returns access_denied; an unknown app gets no redirect at all', async () => {
  const { setLeaveTo } = await import('../src/Consent');
  const left: string[] = []; setLeaveTo(url => { left.push(url); });
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; f.control.role = 'user'; const user = userEvent.setup();
  window.history.replaceState(null, '', '/oauth/authorize?client_id=mmc_x&state=s1');
  const { unmount } = render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 1, name: 'Claude wil je account gebruiken' });
  await user.click(screen.getByRole('button', { name: 'Weigeren' }));
  await screen.findByText('Je hebt Claude geen toegang gegeven.');
  await waitFor(() => assert.equal(left.length, 1));
  assert.match(left[0], /error=access_denied&state=s1/);
  unmount();
  f.control.oauthUnknown = true; left.length = 0;
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 1, name: 'Deze koppeling werkt niet' });
  assert.ok(screen.getByText('Deze app kennen we niet. Begin opnieuw in de app die je wilt koppelen.'));
  assert.equal(screen.queryByRole('button', { name: 'Toestaan' }), null);
  assert.equal(left.length, 0, 'an app the server does not know never gets the user back');
});
test('a request with a mistake on /oauth/authorize goes back to the app only with a click', async () => {
  const { setLeaveTo } = await import('../src/Consent');
  const left: string[] = []; setLeaveTo(url => { left.push(url); });
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; f.control.role = 'user'; f.control.oauthMistake = true; const user = userEvent.setup();
  window.history.replaceState(null, '', '/oauth/authorize?client_id=mmc_x&state=s3');
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 1, name: 'Deze koppeling werkt niet' });
  assert.ok(screen.getByText('Claude vroeg om je account op een manier die niet klopt. Ga terug en probeer het daar opnieuw.'));
  assert.equal(left.length, 0, 'no redirect by itself');
  await user.click(screen.getByRole('button', { name: 'Terug naar claude.ai' }));
  assert.deepEqual(left, ['https://claude.ai/api/mcp/auth_callback?error=invalid_request&state=s3']);
});
test('an app question is dropped when the signed-out visitor goes elsewhere', async () => {
  const f = fixture(); f.control.requireSignIn = true;
  window.history.replaceState(null, '', '/oauth/authorize?client_id=mmc_x&state=s4');
  const { unmount } = render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { name: 'Inloggen of account maken' });
  unmount();
  resetNavigation(); window.history.replaceState(null, '', '/tips-tegen-oplichting');
  const second = render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 1, name: 'Tips tegen oplichting' });
  second.unmount();
  resetNavigation(); window.history.replaceState(null, '', '/'); f.control.signedIn = true;
  render(<App api={f.api} pollInterval={25} />);
  await waitFor(() => assert.equal(window.location.pathname, '/'));
  await new Promise(resolve => setTimeout(resolve, 100));
  assert.equal(window.location.pathname, '/', 'no jump to the old question');
});
test('signing up after an app asked for the account comes back to its question', async () => {
  const f = fixture(); f.control.requireSignIn = true;
  window.history.replaceState(null, '', '/oauth/authorize?client_id=mmc_x&state=s2');
  const { unmount } = render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { name: 'Inloggen of account maken' });
  unmount();
  // Gratis starten, the code from the email, and the dashboard opens: the question comes back.
  resetNavigation(); window.history.replaceState(null, '', '/'); f.control.signedIn = true;
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 1, name: 'Claude wil je account gebruiken' });
  assert.equal(window.location.pathname + window.location.search, '/oauth/authorize?client_id=mmc_x&state=s2');
});
test('Profiel lists the apps that signed in with OAuth, and Ontkoppelen ends one', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; f.control.role = 'user'; const user = userEvent.setup();
  f.control.agentApps = [{ id: 'g1', name: 'Claude', redirect_host: 'claude.ai', created_at: '2026-11-14T10:00:00Z', last_used_at: new Date(Date.now() - 5 * 60000).toISOString() }];
  window.history.replaceState(null, '', '/account');
  render(<App api={f.api} pollInterval={25} />);
  const card = within(await screen.findByRole('region', { name: 'AI-agents' }));
  const apps = within(await card.findByRole('list', { name: 'Gekoppelde apps' }));
  assert.ok(apps.getByText('Claude'));
  const appHost = apps.getByText('claude.ai');
  assert.equal(appHost.tagName, 'BDI', 'the host apart from the name the app chose (#112)');
  assert.equal(appHost.parentElement?.textContent, 'stuurt terug naar claude.ai');
  assert.ok(apps.getByText('gekoppeld 14 november · laatst gebruikt 5 min geleden'));
  await user.click(apps.getByRole('button', { name: 'Claude (claude.ai) ontkoppelen' }));
  await card.findByText('Claude is ontkoppeld. Die app kan niets meer met je account.');
  assert.equal(card.queryByRole('list', { name: 'Gekoppelde apps' }), null);
  assert.ok(f.requests.some(r => r.method === 'POST' && r.path === '/api/account/oauth-grants/g1/revoke'));
});
test('Profiel tells two apps of the same name apart by where they send you back, an app scheme as an app (#112)', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; f.control.role = 'user'; const user = userEvent.setup();
  const used = new Date(Date.now() - 5 * 60000).toISOString();
  f.control.agentApps = [
    { id: 'g1', name: 'Claude', redirect_host: 'claude.ai', created_at: '2026-11-14T10:00:00Z', last_used_at: used },
    { id: 'g2', name: 'Claude', redirect_host: 'claude.ai://auth', created_at: '2026-11-15T10:00:00Z', last_used_at: used },
  ];
  window.history.replaceState(null, '', '/account');
  render(<App api={f.api} pollInterval={25} />);
  const card = within(await screen.findByRole('region', { name: 'AI-agents' }));
  const apps = within(await card.findByRole('list', { name: 'Gekoppelde apps' }));
  assert.equal(apps.getByText('claude.ai://auth').parentElement?.textContent, 'stuurt terug naar de app die opent met claude.ai://auth', 'a scheme that looks like a site says it is an app');
  assert.ok(apps.getByRole('button', { name: 'Claude (claude.ai) ontkoppelen' }));
  await user.click(apps.getByRole('button', { name: 'Claude (claude.ai://auth) ontkoppelen' }));
  await waitFor(() => assert.ok(f.requests.some(r => r.method === 'POST' && r.path === '/api/account/oauth-grants/g2/revoke')));
  assert.ok(!f.requests.some(r => r.path === '/api/account/oauth-grants/g1/revoke'), 'the other Claude stays');
});
test('the account page changes the password, signs out the other browsers, and asks before a half-filled form is lost', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; f.control.role = 'user'; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  await user.click((await appMenu(user)).getByRole('link', { name: 'Profiel' }));
  const heading = await screen.findByRole('heading', { level: 2, name: 'Profiel' });
  assert.equal(window.location.pathname, '/account');
  assert.equal(document.activeElement, heading);
  assert.equal(document.title, 'Profiel · Marktplaats Monitor');
  assert.equal((await appMenu(user)).getByRole('link', { name: 'Profiel' }).getAttribute('aria-current'), 'page');
  await user.keyboard('{Escape}');
  for (const name of ['E-mailadres', 'Wachtwoord', 'Ingelogd', 'Account verwijderen']) assert.ok(screen.getByRole('region', { name }), name);
  await screen.findByText(/Lid sinds 2 november 2026\./);
  // Overal uitloggen: the count goes to 0; the button stays, as keys, apps and Telegram end too (#107).
  const sessions = within(screen.getByRole('region', { name: 'Ingelogd' }));
  assert.ok(sessions.getByText('Je bent hier ingelogd, en in 2 andere browsers. Overal uitloggen logt die 2 uit, trekt je AI-sleutels in, ontkoppelt je apps en Telegram, en stopt een e-mailwijziging die nog wacht. Hier blijf je ingelogd.'));
  await user.click(sessions.getByRole('button', { name: 'Overal uitloggen' }));
  await sessions.findByText('Je andere browsers zijn uitgelogd, je AI-sleutels ingetrokken en je apps en Telegram ontkoppeld. Koppel Telegram opnieuw om meldingen te krijgen.');
  assert.equal(document.activeElement, sessions.getByRole('heading', { name: 'Ingelogd' }), 'focus goes to its card');
  assert.ok(sessions.getByText('Je bent alleen hier ingelogd. Overal uitloggen trekt toch je AI-sleutels in, ontkoppelt je apps en Telegram, stopt een e-mailwijziging die nog wacht, en zet hier een nieuwe sessie in de plaats, zodat een kopie van deze niet meer werkt.'));
  assert.equal((sessions.getByRole('button', { name: 'Overal uitloggen' }) as HTMLButtonElement).disabled, false);
  // The password: a wrong current one says so; the right one closes the form.
  const card = within(screen.getByRole('region', { name: 'Wachtwoord' }));
  await user.click(card.getByRole('button', { name: 'Wijzigen' }));
  await user.type(screen.getByLabelText('Huidig wachtwoord'), 'verkeerd wachtwoord');
  await user.type(screen.getByLabelText('Nieuw wachtwoord'), 'nieuw wachtwoord 456');
  await user.click(card.getByRole('button', { name: 'Wachtwoord opslaan' }));
  assert.equal((await card.findByRole('alert')).textContent, 'Dit wachtwoord klopt niet.');
  const current = screen.getByLabelText('Huidig wachtwoord');
  assert.equal(current.getAttribute('aria-invalid'), 'true', 'the error belongs to the password that was wrong');
  assert.equal(current.getAttribute('aria-describedby'), 'account-password-error');
  await waitFor(() => assert.equal(document.activeElement, current));
  assert.equal(screen.getByLabelText('Nieuw wachtwoord').getAttribute('aria-invalid'), null);
  await user.clear(screen.getByLabelText('Huidig wachtwoord'));
  await user.type(screen.getByLabelText('Huidig wachtwoord'), 'correct horse battery');
  await user.click(card.getByRole('button', { name: 'Wachtwoord opslaan' }));
  const saved = await card.findByText('Je wachtwoord is gewijzigd. Je andere browsers zijn uitgelogd, je AI-sleutels ingetrokken en je apps en Telegram ontkoppeld. Koppel Telegram opnieuw om meldingen te krijgen.');
  assert.equal(saved.parentElement?.getAttribute('role'), 'status', 'a screen reader hears it');
  assert.equal(screen.queryByLabelText('Nieuw wachtwoord'), null);
  assert.equal(document.activeElement, card.getByRole('button', { name: 'Wijzigen' }), 'focus goes back to the card');
  assert.deepEqual(f.requests.filter(r => r.path === '/api/account/password').at(-1)?.body, { current: 'correct horse battery', password: 'nieuw wachtwoord 456' });
  // A half-filled form asks before it is lost.
  await user.click(card.getByRole('button', { name: 'Wijzigen' }));
  await user.type(screen.getByLabelText('Nieuw wachtwoord'), 'nog niet klaar');
  await user.click(screen.getByRole('button', { name: 'Producten', exact: true }));
  await screen.findByRole('dialog');
  await user.click(screen.getByRole('button', { name: 'Verder bewerken' }));
  assert.equal((screen.getByLabelText('Nieuw wachtwoord') as HTMLInputElement).value, 'nog niet klaar');
  await user.click(screen.getByRole('button', { name: 'Producten', exact: true }));
  await user.click(screen.getByRole('button', { name: 'Wijzigingen weggooien' }));
  await screen.findByRole('button', { name: 'PS5 bewerken' });
  assert.equal(window.location.pathname, '/');
});
test('changing the email address shows the address that waits, which can be sent again or withdrawn', async () => {
  window.history.replaceState(null, '', '/account');
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; f.control.role = 'user'; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 2, name: 'Profiel' });
  const card = within(screen.getByRole('region', { name: 'E-mailadres' }));
  await user.click(card.getByRole('button', { name: 'Wijzigen' }));
  assert.ok(card.getByText('Nu: ik@voorbeeld.nl'));
  await user.click(card.getByRole('button', { name: 'Stuur bevestigingslink' }));
  assert.equal(card.getByRole('alert').textContent, 'Vul een nieuw e-mailadres en je wachtwoord in.');
  await user.type(screen.getByLabelText('Nieuw e-mailadres'), 'nieuw@voorbeeld.nl');
  await user.type(screen.getByLabelText('Huidig wachtwoord'), 'correct horse battery');
  await user.click(card.getByRole('button', { name: 'Stuur bevestigingslink' }));
  await card.findByText(/^Wacht op bevestiging van nieuw@voorbeeld.nl\. Klik op de link in die mail\. De link werkt tot /);
  assert.ok(card.getByText('We stuurden een link naar nieuw@voorbeeld.nl.'));
  await user.click(card.getByRole('button', { name: 'Opnieuw sturen' }));
  await card.findByText('We stuurden een nieuwe link. De vorige werkt niet meer.');
  await user.click(card.getByRole('button', { name: 'Intrekken' }));
  await card.findByText('Je wijziging is ingetrokken. Je e-mailadres blijft hetzelfde.');
  assert.equal(card.queryByText(/Wacht op bevestiging/), null);
  assert.deepEqual(f.requests.filter(r => r.path.startsWith('/api/account/email')).map(r => r.path), ['/api/account/email', '/api/account/email/resend', '/api/account/email/cancel']);
});
test('deleting asks in a dialog that starts on Annuleren, and signing in again offers Account herstellen', async () => {
  window.history.replaceState(null, '', '/account');
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; f.control.role = 'user'; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 2, name: 'Profiel' });
  await user.click(screen.getByRole('button', { name: 'Account verwijderen…' }));
  const dialog = within(await screen.findByRole('dialog', { name: 'Account verwijderen?' }));
  assert.equal(document.activeElement, dialog.getByRole('button', { name: 'Annuleren' }));
  assert.equal(document.getElementById('delete-dialog')?.getAttribute('aria-describedby'), 'delete-stops delete-keeps', 'what a delete does is read out');
  const remove = dialog.getByRole('button', { name: 'Account verwijderen' }) as HTMLButtonElement;
  assert.equal(remove.disabled, true, 'it waits for the password');
  await user.type(dialog.getByLabelText('Wachtwoord'), 'verkeerd wachtwoord');
  await user.click(remove);
  assert.equal((await dialog.findByRole('alert')).textContent, 'Dit wachtwoord klopt niet.');
  await waitFor(() => assert.equal(document.activeElement, dialog.getByLabelText('Wachtwoord')));
  await user.clear(dialog.getByLabelText('Wachtwoord'));
  await user.type(dialog.getByLabelText('Wachtwoord'), 'correct horse battery');
  await user.click(remove);
  await screen.findByRole('heading', { level: 1, name: 'Je account is verwijderd' });
  assert.equal(window.location.pathname, '/account-verwijderd');
  assert.ok(screen.getByText(/We stuurden een bevestiging naar ik@voorbeeld\.nl\./));
  // Signing in again: the right password shows G instead of the dashboard.
  window.history.replaceState(null, '', '/inloggen');
  cleanup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { name: 'Welkom terug' });
  await user.type(screen.getByLabelText('E-mail'), 'ik@voorbeeld.nl');
  await user.type(screen.getByLabelText('Wachtwoord'), 'correct horse battery{Enter}');
  const g = await screen.findByRole('heading', { level: 1, name: 'Je account is verwijderd' });
  assert.equal(document.activeElement, g);
  assert.ok(screen.getByText('Je hebt je account verwijderd op 2 november 2026. Herstellen kan tot 30 dagen daarna.'));
  await user.click(screen.getByRole('button', { name: 'Account herstellen' }));
  await screen.findByText('Welkom terug. Je account is hersteld; je product staat op pauze.');
  assert.equal(f.requests.filter(r => r.path === '/api/login').at(-1)?.body.restore, true);
});
test('a restore that the limits kept a product archived for says so', async () => {
  window.history.replaceState(null, '', '/inloggen');
  const f = fixture(); f.control.requireSignIn = true; f.control.deleted = true; f.control.keptArchived = 1; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { name: 'Welkom terug' });
  await user.type(screen.getByLabelText('E-mail'), 'ik@voorbeeld.nl');
  await user.type(screen.getByLabelText('Wachtwoord'), 'correct horse battery{Enter}');
  await user.click(await screen.findByRole('button', { name: 'Account herstellen' }));
  await screen.findByText('Welkom terug. Je account is hersteld. Eén product bleef gearchiveerd, omdat je al het maximum volgt.');
});
test('an account deleted more than 30 days ago gets no Account herstellen, and is told where to ask (#113)', async () => {
  window.history.replaceState(null, '', '/inloggen');
  const f = fixture(); f.control.requireSignIn = true; f.control.deleted = true; f.control.restoreExpired = true; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { name: 'Welkom terug' });
  await user.type(screen.getByLabelText('E-mail'), 'ik@voorbeeld.nl');
  await user.type(screen.getByLabelText('Wachtwoord'), 'correct horse battery{Enter}');
  await screen.findByRole('heading', { name: 'Je account is verwijderd' });
  assert.ok(screen.getByText(/Die 30 dagen zijn voorbij/));
  assert.equal(screen.queryByRole('button', { name: 'Account herstellen' }), null);
  assert.ok(screen.getByRole('link', { name: 'Terug naar de homepage' }));
  assert.equal(screen.getByRole('link', { name: 'Contact' }).getAttribute('href'), '/contact');
});
test('when the 30 days run out while the restore screen is open, Account herstellen turns into the note (#113)', async () => {
  window.history.replaceState(null, '', '/inloggen');
  const f = fixture(); f.control.requireSignIn = true; f.control.deleted = true; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { name: 'Welkom terug' });
  await user.type(screen.getByLabelText('E-mail'), 'ik@voorbeeld.nl');
  await user.type(screen.getByLabelText('Wachtwoord'), 'correct horse battery{Enter}');
  const restore = await screen.findByRole('button', { name: 'Account herstellen' });
  f.control.restoreExpired = true;
  await user.click(restore);
  await screen.findByText(/Die 30 dagen zijn voorbij/);
  assert.equal(screen.queryByRole('button', { name: 'Account herstellen' }), null);
  assert.equal(screen.getByRole('link', { name: 'Contact' }).getAttribute('href'), '/contact');
});
test('an admin’s account page has no delete button, and signed out it asks to log in first', async () => {
  window.history.replaceState(null, '', '/account');
  const f = fixture(); f.control.requireSignIn = true; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { name: 'Welkom terug' });
  await user.type(screen.getByLabelText('E-mail'), 'ik@voorbeeld.nl');
  await user.type(screen.getByLabelText('Wachtwoord'), 'correct horse battery{Enter}');
  await screen.findByRole('heading', { level: 2, name: 'Profiel' });
  assert.equal(window.location.pathname, '/account');
  assert.ok(screen.getByText(/Rol: Beheerder/));
  assert.ok(screen.getByText(/Je bent beheerder/));
  assert.equal(screen.queryByRole('button', { name: 'Account verwijderen…' }), null);
  // Signing out leaves the account page.
  await user.click((await appMenu(user)).getByRole('button', { name: 'Uitloggen' }));
  await screen.findByRole('link', { name: 'Inloggen' });
  assert.equal(window.location.pathname, '/');
  cleanup();
  window.history.replaceState(null, '', '/en/account');
  f.control.signedIn = true;
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 2, name: 'Profile' });
  assert.ok(screen.getByRole('region', { name: 'Email address' }));
  await screen.findByText(/Member since 2 November 2026\./);
});
test('the links from the account emails confirm a new address, or change it back and lead to a new password', async () => {
  const f = fixture(); f.control.requireSignIn = true; const user = userEvent.setup();
  window.history.replaceState(null, '', '/e-mail-bevestigen#t=' + 'cd'.repeat(32));
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 1, name: 'Bevestig je nieuwe e-mailadres' });
  assert.equal(window.location.hash, '', 'the token leaves the address bar');
  assert.ok(screen.getByText('Je account gaat over van ik@voorbeeld.nl naar nieuw@voorbeeld.nl.'));
  assert.equal(f.requests.filter(r => r.path === '/api/email-change/confirm').length, 0, 'opening the page uses nothing');
  await user.click(screen.getByRole('button', { name: 'Bevestigen' }));
  await screen.findByRole('heading', { level: 1, name: 'Je e-mailadres is gewijzigd' });
  await user.click(screen.getByRole('link', { name: 'Inloggen' }));
  await screen.findByRole('heading', { name: 'Welkom terug' });
  assert.equal((screen.getByLabelText('E-mail') as HTMLInputElement).value, 'nieuw@voorbeeld.nl');
  cleanup();
  // A used link says what to do now, in the page's words.
  window.history.replaceState(null, '', '/e-mail-bevestigen#t=' + 'cd'.repeat(32));
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 1, name: 'Deze link werkt niet meer' });
  assert.ok(screen.getByText('Een link werkt 24 uur en één keer. Vraag op je accountpagina een nieuwe aan.'));
  assert.equal(screen.getByRole('link', { name: 'Naar je account' }).getAttribute('href'), '/account');
  cleanup();
  window.history.replaceState(null, '', '/e-mail-terugzetten#t=' + 'ef'.repeat(32));
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 1, name: 'Zet je e-mailadres terug' });
  assert.ok(screen.getByText('Op 2 november 2026 is het e-mailadres van je account gewijzigd naar nieuw@voorbeeld.nl.'));
  await user.click(screen.getByRole('button', { name: 'Terugzetten en iedereen uitloggen' }));
  await screen.findByRole('heading', { level: 1, name: 'Kies een nieuw wachtwoord' });
  assert.equal(window.location.pathname, '/nieuw-wachtwoord');
  assert.equal(window.location.hash, '');
});
test('a link that fails in passing keeps its button, and signed in as its account the page leads back to it', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; const user = userEvent.setup();
  window.history.replaceState(null, '', '/e-mail-bevestigen#t=' + 'cd'.repeat(32));
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 1, name: 'Bevestig je nieuwe e-mailadres' });
  f.control.linkDown = true;
  await user.click(screen.getByRole('button', { name: 'Bevestigen' }));
  assert.equal((await screen.findByRole('alert')).textContent, 'Er ging iets mis. Probeer het opnieuw.');
  assert.ok(screen.getByRole('heading', { level: 1, name: 'Bevestig je nieuwe e-mailadres' }), 'the link still works');
  f.control.linkDown = false;
  await user.click(screen.getByRole('button', { name: 'Bevestigen' }));
  await screen.findByRole('heading', { level: 1, name: 'Je e-mailadres is gewijzigd' });
  // The session again: this browser is signed in as the account, with its new address.
  assert.equal((await screen.findByRole('link', { name: 'Naar je account' })).getAttribute('href'), '/account');
  cleanup();
  // A dead undo link sends whoever lost the account to the contact page.
  window.history.replaceState(null, '', '/e-mail-terugzetten#t=' + '01'.repeat(32));
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 1, name: 'Deze link werkt niet meer' });
  assert.equal(screen.getByRole('link', { name: 'Neem contact op' }).getAttribute('href'), '/contact');
});
test('the contact page links the account page and the password page', async () => {
  window.history.replaceState(null, '', '/contact');
  const f = fixture(); f.control.requireSignIn = true;
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 1, name: 'Contact' });
  assert.equal(screen.getByRole('link', { name: 'accountpagina' }).getAttribute('href'), '/account');
  assert.equal(screen.getByRole('link', { name: 'nieuw wachtwoord aanvragen' }).getAttribute('href'), '/wachtwoord-vergeten');
});

// A phone, as the media queries see it: no mouse, and every other query
// matches, so motion is off and the logo's eyes keep still. jsdom has no
// matchMedia of its own.
function onPhone() {
  const query = (media: string) => ({ media, matches: media !== mouseQuery, onchange: null,
    addListener() {}, removeListener() {}, addEventListener() {}, removeEventListener() {}, dispatchEvent: () => false });
  window.matchMedia = query as unknown as typeof window.matchMedia;
  return () => { delete (window as { matchMedia?: unknown }).matchMedia; };
}
test('the app menu holds the account and Uitloggen, and closes on Escape, a tap outside and a choice', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  const toggle = screen.getByRole('button', { name: /^Menu, / });
  assert.equal(toggle.getAttribute('aria-expanded'), 'false');
  assert.equal(document.getElementById('app-menu'), null, 'a closed menu is not in the page');
  await user.click(toggle);
  assert.equal(toggle.getAttribute('aria-expanded'), 'true');
  assert.equal(toggle.getAttribute('aria-controls'), 'app-menu');
  const menu = () => within(document.getElementById('app-menu')!);
  assert.ok(menu().getByText('ik@voorbeeld.nl'));
  assert.ok(menu().getByText('Beheerder'));
  assert.equal(menu().getByRole('link', { name: 'Profiel' }).getAttribute('href'), '/account');
  assert.ok(menu().getByRole('navigation', { name: 'Taal' }), 'the language moves into the menu too');
  act(() => menu().getByRole('link', { name: 'Profiel' }).focus());
  await user.keyboard('{Escape}');
  assert.equal(toggle.getAttribute('aria-expanded'), 'false');
  assert.equal(document.activeElement, toggle, 'Escape in the menu gives the button its focus back');
  await user.click(toggle);
  act(() => screen.getByRole('button', { name: 'Product toevoegen' }).focus());
  assert.equal(toggle.getAttribute('aria-expanded'), 'false', 'the focus leaving the menu closes it');
  await user.click(toggle);
  await user.click(document.getElementById('page-title')!);
  assert.equal(toggle.getAttribute('aria-expanded'), 'false', 'a tap outside closes it');
  await user.click(toggle);
  await user.click(menu().getByRole('link', { name: 'Profiel' }));
  await screen.findByRole('heading', { level: 2, name: 'Profiel' });
  assert.equal(window.location.pathname, '/account');
  assert.equal(toggle.getAttribute('aria-expanded'), 'false', 'choosing an item closes it');
  await user.click(toggle);
  await user.click(menu().getByRole('button', { name: 'Uitloggen' }));
  await screen.findByRole('link', { name: 'Inloggen' });
  assert.equal(f.requests.some(r => r.path === '/api/logout' && r.method === 'POST'), true);
});
test('with unsaved changes, Uitloggen in the app menu is off and the menu says why in words', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await user.click(await screen.findByRole('button', { name: 'Producten', exact: true }));
  await user.click(await screen.findByRole('button', { name: 'PS5 bewerken' }));
  fireEvent.change(screen.getByLabelText('Product of zoekterm'), { target: { value: 'PS5 Slim' } });
  await user.click(screen.getByRole('button', { name: /^Menu, / }));
  const menu = within(document.getElementById('app-menu')!);
  const signOut = menu.getByRole('button', { name: 'Uitloggen' }) as HTMLButtonElement;
  assert.equal(signOut.disabled, true);
  const reason = menu.getByText('Sla eerst je wijzigingen op of gooi ze weg.');
  assert.equal(signOut.getAttribute('aria-describedby'), reason.id);
  // Account asks first; keeping the changes gives the focus back to the menu button, as the link has gone.
  await user.click(menu.getByRole('link', { name: 'Profiel' }));
  const dialog = await screen.findByRole('dialog', { name: 'Wijzigingen weggooien?' });
  const leave = document.getElementById('leave-dialog') as HTMLDialogElement;
  const menuButton = screen.getByRole('button', { name: /^Menu, / });
  let openWhenFocused: boolean | null = null;
  menuButton.addEventListener('focus', () => { openWhenFocused = leave.open; }, { once: true });
  await user.click(within(dialog).getByRole('button', { name: 'Verder bewerken' }));
  assert.equal(document.activeElement, menuButton);
  assert.equal(openWhenFocused, false, 'the dialog closes before the focus moves: an open modal makes the page inert');
  assert.equal(window.location.pathname, '/');
});
// Back and Forward (#127) through the real history: jsdom moves and says so
// a moment later.
async function browserMove(steps: number) {
  const popped = new Promise(resolve => window.addEventListener('popstate', resolve, { once: true }));
  window.history.go(steps);
  await act(async () => { await popped; });
}
test('Back with unsaved product changes stays and asks, Verder bewerken keeps them, and discarding goes back', async () => {
  const { go } = await import('../src/router');
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  act(() => go('/privacy', false, 'en'));
  await screen.findByRole('heading', { level: 1, name: 'Privacy policy' });
  act(() => go('/', false, 'nl'));
  await user.click(await screen.findByRole('button', { name: 'Producten', exact: true }));
  await user.click(await screen.findByRole('button', { name: 'PS5 bewerken' }));
  fireEvent.change(screen.getByLabelText('Product of zoekterm'), { target: { value: 'PS5 Slim' } });
  screen.getByLabelText('Product of zoekterm').focus();
  const entries = window.history.length;
  await browserMove(-1);
  const dialog = await screen.findByRole('dialog', { name: 'Wijzigingen weggooien?' });
  await waitFor(() => assert.equal(window.location.pathname, '/', 'the move is undone'));
  assert.equal(window.history.length, entries, 'by going forward again, not with a new entry');
  await user.click(within(dialog).getByRole('button', { name: 'Verder bewerken' }));
  assert.equal((screen.getByLabelText('Product of zoekterm') as HTMLInputElement).value, 'PS5 Slim');
  assert.equal(document.activeElement, screen.getByLabelText('Product of zoekterm'), 'the focus goes back where it was');
  // Back again: discarding goes there, in its language, and Forward returns.
  await browserMove(-1);
  await user.click(within(await screen.findByRole('dialog', { name: 'Wijzigingen weggooien?' })).getByRole('button', { name: 'Wijzigingen weggooien' }));
  await screen.findByRole('heading', { level: 1, name: 'Privacy policy' });
  assert.equal(window.location.pathname, '/en/privacy');
  assert.equal(window.history.length, entries, 'the history keeps its order');
  await browserMove(1);
  await screen.findByRole('heading', { name: 'PS5' });
  assert.equal(window.location.pathname, '/');
  assert.equal(screen.queryByRole('dialog'), null, 'nothing unsaved any more');
});
test('Forward with unsaved changes asks too, and discarding goes forward', async () => {
  const { go } = await import('../src/router');
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  act(() => go('/contact'));
  await browserMove(-1);
  await user.click(await screen.findByRole('button', { name: 'Producten', exact: true }));
  await user.click(await screen.findByRole('button', { name: 'PS5 bewerken' }));
  fireEvent.change(screen.getByLabelText('Product of zoekterm'), { target: { value: 'PS5 Slim' } });
  await browserMove(1);
  await user.click(within(await screen.findByRole('dialog', { name: 'Wijzigingen weggooien?' })).getByRole('button', { name: 'Verder bewerken' }));
  await waitFor(() => assert.equal(window.location.pathname, '/'));
  assert.equal((screen.getByLabelText('Product of zoekterm') as HTMLInputElement).value, 'PS5 Slim');
  await browserMove(1);
  await user.click(within(await screen.findByRole('dialog', { name: 'Wijzigingen weggooien?' })).getByRole('button', { name: 'Wijzigingen weggooien' }));
  await waitFor(() => assert.equal(window.location.pathname, '/contact'));
});
test('two entries back at once asks once, Verder bewerken keeps editing, and discarding lands on the entry chosen', async () => {
  const { go } = await import('../src/router');
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  act(() => { go('/contact'); go('/privacy'); go('/'); });
  await user.click(await screen.findByRole('button', { name: 'Producten', exact: true }));
  await user.click(await screen.findByRole('button', { name: 'PS5 bewerken' }));
  fireEvent.change(screen.getByLabelText('Product of zoekterm'), { target: { value: 'PS5 Slim' } });
  await browserMove(-2);
  const dialog = await screen.findByRole('dialog', { name: 'Wijzigingen weggooien?' });
  await waitFor(() => assert.equal(window.location.pathname, '/'));
  await user.click(within(dialog).getByRole('button', { name: 'Verder bewerken' }));
  assert.equal(screen.queryByRole('dialog'), null);
  assert.equal((screen.getByLabelText('Product of zoekterm') as HTMLInputElement).value, 'PS5 Slim');
  await browserMove(-2);
  await user.click(within(await screen.findByRole('dialog', { name: 'Wijzigingen weggooien?' })).getByRole('button', { name: 'Wijzigingen weggooien' }));
  await waitFor(() => assert.equal(window.location.pathname, '/contact'));
});
test('on Profiel a half-filled form asks before Back, and Forward without changes just goes', async () => {
  const { go } = await import('../src/router');
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; f.control.role = 'user'; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  act(() => go('/account'));
  const card = within(await screen.findByRole('region', { name: 'Wachtwoord' }));
  await user.click(card.getByRole('button', { name: 'Wijzigen' }));
  await user.type(screen.getByLabelText('Huidig wachtwoord'), 'oud');
  await browserMove(-1);
  const dialog = await screen.findByRole('dialog', { name: 'Wijzigingen weggooien?' });
  await waitFor(() => assert.equal(window.location.pathname, '/account'));
  await user.click(within(dialog).getByRole('button', { name: 'Wijzigingen weggooien' }));
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  assert.equal(window.location.pathname, '/');
  await browserMove(1);
  await screen.findByRole('heading', { level: 2, name: 'Profiel' });
  assert.equal(screen.queryByRole('dialog'), null);
});
test('the homepage menu ends with Gratis starten, and a tap outside closes it', async () => {
  const f = fixture(); f.control.requireSignIn = true; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('link', { name: 'Gratis starten' });
  const toggle = screen.getByRole('button', { name: 'Menu' });
  const menu = within(screen.getByRole('navigation', { name: 'Menu' }));
  assert.equal(menu.queryByRole('link', { name: 'Gratis starten' }), null, 'only in the open menu, so the page has one at a time');
  await user.click(toggle);
  assert.equal(document.activeElement, menu.getByRole('link', { name: 'Hoe het werkt' }), 'the menu comes before its button, so the focus goes into it, also after a tap');
  const last = menu.getAllByRole('link').at(-1)!;
  assert.equal(last.textContent, 'Gratis starten');
  assert.equal(last.getAttribute('href'), '/starten');
  await user.click(screen.getByRole('heading', { name: /Stop met eeuwig zoeken/ }));
  assert.equal(toggle.getAttribute('aria-expanded'), 'false');
  // Opened from the keyboard too.
  const first = menu.getByRole('link', { name: 'Hoe het werkt' });
  act(() => toggle.focus());
  await user.keyboard('{Enter}');
  assert.equal(document.activeElement, first);
  await user.click(menu.getByRole('link', { name: 'Gratis starten' }));
  await screen.findByRole('heading', { name: 'Wil je MCP gebruiken?' });
});
async function openPhoneSheet(f: ReturnType<typeof fixture>, user: ReturnType<typeof userEvent.setup>) {
  render(<App api={f.api} pollInterval={100000} />);
  await user.click(await screen.findByRole('button', { name: 'Producten', exact: true }));
  await user.click(await screen.findByRole('button', { name: 'PS5 bewerken' }));
  await user.click(screen.getByRole('tab', { name: 'Meldingen' }));
  await user.click(await screen.findByRole('button', { name: 'Koppel Telegram' }));
  return screen.findByRole('dialog', { name: 'Wil je een bericht bij een deal?' });
}
// The phone's browser follows the links in these tests; jsdom would only complain.
const stayHere = (sheet: HTMLElement) => sheet.addEventListener('click', event => event.preventDefault());
test('on a phone the sheet is one tap: Open Telegram is a link at once, and coming back looks at once', async () => {
  const f = fixture(), user = userEvent.setup();
  const desktop = onPhone();
  try {
    // The app's poll is slowed down, so the dashboard can't show the link first. The sheet's
    // own look comes every 2 seconds; the test waits 1 second, so only coming back can show it.
    const sheet = await openPhoneSheet(f, user);
    const open = await within(sheet).findByRole('link', { name: 'Open Telegram' });
    assert.equal(open.getAttribute('href'), 'https://t.me/MonitorBot?start=abc');
    assert.equal(open.getAttribute('target'), '_blank');
    assert.equal(open.getAttribute('rel'), 'noopener noreferrer');
    assert.equal(document.activeElement, open, 'the focus stayed on it while the code came in');
    assert.equal(within(sheet).queryByRole('img', { name: 'QR-code die Telegram opent' }), null, 'no QR code to scan with the phone itself');
    // Back from Telegram: the page looks at once instead of on its two-second timer.
    act(() => f.setChat('linked', 'Sam'));
    act(() => { document.dispatchEvent(new dom.window.Event('visibilitychange')); });
    await within(sheet).findByRole('heading', { name: 'Gekoppeld met Telegram · Sam' }, { timeout: 1000 });
  } finally { desktop(); }
});
test('on Android, Open Telegram goes straight to the app, with the Play Store if it is missing', async () => {
  const f = fixture(), user = userEvent.setup();
  const desktop = onPhone();
  Object.defineProperty(navigator, 'userAgent', { configurable: true, get: () => 'Mozilla/5.0 (Linux; Android 14; Pixel 8)' });
  try {
    const sheet = await openPhoneSheet(f, user);
    const open = await within(sheet).findByRole('link', { name: 'Open Telegram' });
    assert.ok(open.getAttribute('href')!.startsWith('intent://resolve?domain=MonitorBot&start=abc#Intent;scheme=tg;S.browser_fallback_url=https%3A%2F%2Fplay.google.com'));
    assert.equal(open.getAttribute('target'), null, 'an intent opens the app from this tab');
  } finally { desktop(); delete (navigator as { userAgent?: string }).userAgent; }
});
test('on a phone, a tap that leaves the page in view says Telegram is missing, and coming back without a link asks again', async () => {
  const f = fixture(), user = userEvent.setup();
  const desktop = onPhone();
  let hidden = false;
  Object.defineProperty(document, 'hidden', { configurable: true, get: () => hidden });
  const visibility = (to: boolean) => { hidden = to; act(() => { document.dispatchEvent(new dom.window.Event('visibilitychange')); }); };
  try {
    const sheet = await openPhoneSheet(f, user);
    stayHere(sheet);
    fireEvent.click(await within(sheet).findByRole('link', { name: 'Open Telegram' }));
    await within(sheet).findByRole('heading', { name: 'Geen Telegram op deze telefoon?' }, { timeout: 4000 });
    assert.equal(within(sheet).getByRole('link', { name: 'Telegram installeren' }).getAttribute('href'), 'https://telegram.org/apps');
    await user.click(within(sheet).getByRole('button', { name: 'Ik heb Telegram al, probeer opnieuw' }));

    // This time Telegram opens, and the user comes back without tapping Start.
    fireEvent.click(await within(sheet).findByRole('link', { name: 'Open Telegram' }));
    visibility(true);
    visibility(false);
    await within(sheet).findByRole('heading', { name: 'Nog niet gekoppeld' }, { timeout: 5000 });
    assert.ok(within(sheet).getByText('Tik in Telegram op Start in de chat met @MonitorBot. Opende Telegram niet? Probeer het nog een keer.'));
    assert.ok(within(sheet).getByRole('link', { name: 'Open Telegram' }));
    assert.equal(within(sheet).queryByRole('heading', { name: 'Geen Telegram op deze telefoon?' }), null, 'it left the page, so the app is there');
  } finally { desktop(); delete (document as { hidden?: boolean }).hidden; }
}, 15000);
test('a language chosen in the app menu closes it and saves it on the account', async () => {
  const f = fixture(), user = userEvent.setup();
  const api: API = async <T,>(path: string, method = 'GET', body?: unknown) => {
    if (path === '/api/account/language') { f.requests.push({ path, method, body }); return { required: false, authenticated: true, account: { email: 'ik@voorbeeld.nl', role: 'admin', language: 'en' } } as T; }
    return f.api<T>(path, method, body);
  };
  render(<App api={api} pollInterval={100000} visit={null} />);
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  const toggle = screen.getByRole('button', { name: /^Menu, / });
  await user.click(toggle);
  await user.click(within(within(document.getElementById('app-menu')!).getByRole('navigation', { name: 'Taal' })).getByRole('link', { name: 'EN' }));
  await waitFor(() => assert.equal(window.location.pathname, '/en/'));
  assert.equal(toggle.getAttribute('aria-expanded'), 'false');
  assert.equal(document.activeElement, toggle, 'the focus stays on the menu button, not on the page');
  assert.deepEqual(f.requests.filter(r => r.path === '/api/account/language').map(r => r.body), [{ language: 'en' }]);
});

// The sidebar (2026-11-11): a rail of icons when folded, and the dashboard's two history panels.
test('the sidebar folds to a rail of icons, keeps every name, and stays folded on the next visit', async () => {
  const f = fixture(), user = userEvent.setup();
  const first = render(<App api={f.api} pollInterval={100000} />);
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  assert.equal(document.querySelector('.app-shell.is-collapsed'), null);
  await user.click(screen.getByRole('button', { name: 'Zijbalk inklappen' }));
  assert.ok(document.querySelector('.app-shell.is-collapsed'));
  for (const name of ['Dashboard', 'Producten', 'Prijschecker', 'Product toevoegen']) assert.ok(screen.getByRole('button', { name, exact: true }), `${name} keeps its name in the rail`);
  assert.equal(window.localStorage.getItem('sidebar-collapsed'), '1');
  first.unmount();
  render(<App api={f.api} pollInterval={100000} />);
  await user.click(await screen.findByRole('button', { name: 'Zijbalk uitklappen' }));
  assert.equal(document.querySelector('.app-shell.is-collapsed'), null);
  assert.equal(window.localStorage.getItem('sidebar-collapsed'), '0');
});

test('Product toevoegen in the sidebar asks first when there are unsaved edits', async () => {
  const { user } = await setup();
  await user.click(screen.getByRole('button', { name: 'PS5 bewerken' }));
  fireEvent.change(screen.getByLabelText('Product of zoekterm'), { target: { value: 'Unsaved' } });
  const add = screen.getByRole('button', { name: 'Product toevoegen' });
  await user.click(add);
  await screen.findByRole('dialog');
  await user.click(screen.getByRole('button', { name: 'Verder bewerken' }));
  assert.equal(document.activeElement, add);
  assert.equal((screen.getByLabelText('Product of zoekterm') as HTMLInputElement).value, 'Unsaved');
  await user.click(add);
  await user.click(screen.getByRole('button', { name: 'Wijzigingen weggooien' }));
  await screen.findByRole('heading', { level: 2, name: 'Wat wil je goedkoop hebben?' });
  assert.equal((document.getElementById('leave-dialog') as HTMLDialogElement).open, false);
  assert.equal(document.activeElement, document.getElementById('page-title'));
  assert.ok(screen.getByRole('button', { name: /Terug naar alle producten/ }), 'it came from Producten, so back goes there');
});

test('Product toevoegen from another page goes back to the dashboard, and leaves the account page', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={100000} />);
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  const nav = within(screen.getByRole('navigation', { name: 'Hoofdmenu' }));
  await user.click(nav.getByRole('button', { name: 'Prijschecker', exact: true }));
  await user.click(screen.getByRole('button', { name: 'Product toevoegen' }));
  await screen.findByRole('heading', { level: 2, name: 'Wat wil je goedkoop hebben?' });
  assert.equal(document.activeElement, document.getElementById('page-title'));
  await user.click(screen.getByRole('button', { name: /Terug naar het dashboard/ }));
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  assert.equal(nav.getByRole('button', { name: 'Dashboard', exact: true }).getAttribute('aria-current'), 'page');
  // On the account page only the Profiel tab is current, and Product toevoegen leaves it.
  await user.click((await appMenu(user)).getByRole('link', { name: 'Profiel' }));
  await screen.findByRole('heading', { level: 2, name: 'Profiel' });
  assert.deepEqual(nav.getAllByRole('button').filter(button => button.getAttribute('aria-current')).map(button => button.getAttribute('title')), ['Profiel'], 'only the Profiel tab');
  await user.click(screen.getByRole('button', { name: 'Product toevoegen' }));
  await screen.findByRole('heading', { level: 2, name: 'Wat wil je goedkoop hebben?' });
  assert.equal(window.location.pathname, '/');
  assert.ok(screen.getByRole('button', { name: /Terug naar het dashboard/ }));
});

test('the products live on Producten only: a name opens its page, and the picker puts products with news first', async () => {
  const f = fixture(), user = userEvent.setup(); populateDeals(f.deals);
  const second = structuredClone(f.data.watches[0]); second.id = 'second'; second.config.search.query = 'Switch OLED';
  f.data.watches.unshift(second);
  const api: API = (path, method, body) => path.includes('/second/deals') ? Promise.resolve({ ...f.deals, items: [], total: 0, at_target: 0 } as any) : f.api(path, method, body);
  render(<App api={api} pollInterval={100000} visit={Date.now() - 60000} />);
  await screen.findByRole('region', { name: 'Overzicht voor Switch OLED' });
  assert.equal(screen.queryByRole('article', { name: 'PS5' }), null, 'no list of products on the dashboard');
  assert.equal(screen.queryByLabelText('Wat wil je hierna goedkoop hebben?'), null, 'the add box sits under the list');
  const picker = screen.getByLabelText('Product') as HTMLSelectElement;
  await waitFor(() => assert.deepEqual(Array.from(picker.querySelectorAll('optgroup')).map(group => [group.label, Array.from(group.querySelectorAll('option')).map(option => option.textContent)]),
    [['Nieuw sinds je laatste bezoek', ['PS5']], ['Verder', ['Switch OLED']]]));
  const products = screen.getByRole('button', { name: /^Producten, 1 nieuw$/ });
  await user.click(products);
  assert.ok(screen.getByLabelText('Wat wil je hierna goedkoop hebben?'));
  await user.click(within(screen.getByRole('article', { name: 'PS5' })).getByRole('button', { name: 'PS5' }));
  await screen.findByRole('heading', { level: 2, name: 'PS5' });
  assert.equal(products.getAttribute('aria-current'), 'page');
  assert.equal(screen.queryByLabelText('Product'), null, 'a product page has no picker');
});

// A product's price history as the server sends it: days in Amsterdam, oldest first.
function priceHistory(days = 30): PriceHistory {
  const now = new Date(), at = (back: number, hour = 12) => new Date(now.getFullYear(), now.getMonth(), now.getDate() - back, hour);
  const day = (back: number) => { const d = at(back); return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`; };
  const list = Array.from({ length: days }, (_, i) => ({ day: day(days - 1 - i), lowest_cents: i < 3 ? null : i < days - 10 ? 27900 : 24000 }));
  return {
    days: list, now_cents: 24000, lowest: { cents: 24000, day: day(9) },
    events: [
      { kind: 'found', at_ms: Math.max(at(0, 0).getTime(), Date.now() - 60000), price_cents: 24000, previous_cents: null, title: 'PS5 Slim Disc + 2 controllers', city: 'Utrecht', item_id: 'm42' },
      { kind: 'price_drop', at_ms: at(1).getTime(), price_cents: 25500, previous_cents: 27900, title: 'PS5 Slim, zo goed als nieuw', city: 'Delft', item_id: 'm7' },
      { kind: 'scam_hidden', at_ms: at(3).getTime(), price_cents: 15000, previous_cents: null, title: 'PS5 Slim nieuw', city: 'Breda', item_id: 'm9' },
      { kind: 'gone', at_ms: at(9).getTime(), price_cents: 24900, previous_cents: null, title: 'PS5 Slim Digital', city: 'Leiden', item_id: 'm3' },
    ],
  };
}

test('the dashboard shows the lowest price per day and what changed, and the period switches', async () => {
  const f = fixture(), user = userEvent.setup(); populateDeals(f.deals);
  f.data.watches[0].config.notifications.max_price_eur = 250;
  const asked: string[] = [], later: (() => void)[] = [];
  const api: API = (path, method, body) => {
    if (path.includes('/history')) {
      asked.push(path);
      // The 3 months wait, to see what the panel shows meanwhile.
      if (path.endsWith('days=90')) return new Promise(resolve => later.push(() => resolve(priceHistory(90) as any)));
      return Promise.resolve(priceHistory(30) as any);
    }
    return f.api(path, method, body);
  };
  render(<App api={api} pollInterval={100000} />);
  await screen.findByRole('img', { name: /^Laagste vraagprijs per dag, de afgelopen 30 dagen\. Laagste €\s240, nu €\s240\.$/ });
  assert.deepEqual(asked, ['/api/watches/default/history?days=30']);
  const panel = within(screen.getByRole('region', { name: 'Laagste prijs' }));
  const lowest = () => Array.from(document.querySelectorAll('.overview-stats > div')).at(-1)!;
  assert.equal(lowest().querySelector('dt')!.textContent, 'Laagste in 30 dagen');
  assert.match(lowest().querySelector('.overview-stat-value')!.textContent!, /^€\s240$/);
  const changes = within(screen.getByRole('region', { name: 'Wat er veranderde' }));
  assert.ok(changes.getByText(/^Nieuwe vondst: €\s240$/));
  assert.ok(changes.getByText(/^\d{2}:\d{2}$/), 'today says the time');
  assert.ok(changes.getByText(/^Omlaag naar €\s255$/));
  assert.ok(changes.getByText(/^was €\s279 · PS5 Slim, zo goed als nieuw$/));
  assert.ok(changes.getByText('gisteren'));
  assert.ok(changes.getByText('Verdachte advertentie weggelaten'));
  assert.ok(changes.getByText(/^€\s249 is niet meer te vinden$/));
  await user.click(panel.getByRole('button', { name: '3 maanden' }));
  assert.deepEqual(asked, ['/api/watches/default/history?days=30', '/api/watches/default/history?days=90']);
  assert.equal(panel.getByRole('button', { name: '3 maanden' }).getAttribute('aria-pressed'), 'true');
  // Until the 3 months arrive, the 30 days stay, named as what they are.
  assert.equal(screen.getByRole('region', { name: 'Laagste prijs' }).getAttribute('aria-busy'), 'true');
  assert.equal(lowest().querySelector('dt')!.textContent, 'Laagste in 30 dagen');
  assert.ok(panel.getByRole('img', { name: /de afgelopen 30 dagen/ }));
  await act(async () => later.forEach(release => release()));
  await waitFor(() => assert.equal(lowest().querySelector('dt')!.textContent, 'Laagste in 3 maanden'));
  assert.ok(panel.getByRole('img', { name: /de afgelopen 3 maanden/ }));
  assert.equal(screen.getByRole('region', { name: 'Laagste prijs' }).getAttribute('aria-busy'), 'false');
});

test('without a history the dashboard leaves the two panels out', async () => {
  const f = fixture(), user = userEvent.setup(); populateDeals(f.deals);
  let calls = 0;
  const api: API = (path, method, body) => {
    if (!path.includes('/history')) return f.api(path, method, body);
    // The first fails; the next, after a check, never answers.
    return calls++ ? new Promise(() => {}) : Promise.reject(new APIError('Niet gevonden', 404, {}));
  };
  render(<App api={api} pollInterval={100000} />);
  await screen.findByRole('link', { name: /PS5 Slim Disc/ });
  await waitFor(() => assert.equal(screen.queryByRole('region', { name: 'Laagste prijs' }), null));
  assert.equal(screen.queryByRole('region', { name: 'Wat er veranderde' }), null);
  assert.ok(screen.getByRole('region', { name: 'Te koop nu' }));
  assert.equal(document.querySelectorAll('.overview-stats > div').length, 3, 'no lowest of the period');
  // A finished check asks again; meanwhile the panels don't come back.
  f.data.watches[0].status.last_success_ms = Date.now();
  await user.click(screen.getByRole('button', { name: 'Vernieuwen' }));
  await waitFor(() => assert.equal(calls, 2));
  assert.equal(screen.queryByRole('region', { name: 'Laagste prijs' }), null);
});

// Gebruikers (admins only): the accounts, what an admin may do to another one,
// and the sign-ups that wait. The fixture's admin is ik@voorbeeld.nl.
async function usersPage(wrap = (api: API) => api, prepare: (f: ReturnType<typeof fixture>) => void = () => {}) {
  const f = fixture(), user = userEvent.setup();
  prepare(f);
  render(<App api={wrap(f.api)} pollInterval={100000} />);
  await user.click(await screen.findByRole('button', { name: 'Gebruikers', exact: true }));
  await screen.findByRole('article', { name: 'anna@voorbeeld.nl' });
  const row = (email: string) => within(screen.getByRole('article', { name: email }));
  const menu = (email: string) => row(email).getByLabelText(`Meer acties voor ${email}`);
  const item = (email: string, name: string) => row(email).getByRole('button', { name }) as HTMLButtonElement;
  const actions = () => f.requests.filter(r => r.method === 'POST' && r.path.startsWith('/api/admin/accounts/')).map(r => [r.path.replace('/api/admin/accounts/', ''), r.body]);
  return { ...f, user, row, menu, item, actions };
}
// The words an item that is off points to.
const reasonOf = (button: HTMLElement) => document.getElementById(button.getAttribute('aria-describedby') ?? '')?.textContent;

test('Gebruikers is in the sidebar for admins only, and a normal account never asks for the accounts', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; f.control.role = 'user'; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  const nav = within(screen.getByRole('navigation', { name: 'Hoofdmenu' }));
  assert.equal(nav.queryByRole('button', { name: 'Gebruikers' }), null);
  for (const name of ['Producten', 'Prijschecker', 'Dashboard']) await user.click(nav.getByRole('button', { name, exact: true }));
  await user.click((await appMenu(user)).getByRole('link', { name: 'Profiel' }));
  await screen.findByRole('heading', { level: 2, name: 'Profiel' });
  assert.equal(f.requests.some(r => r.path.startsWith('/api/admin')), false, 'a normal account never asks');
  assert.equal(nav.queryByRole('button', { name: 'Onderhandelingen' }), null);
  assert.equal(f.requests.some(r => r.path.startsWith('/api/negotiations')), false, 'nor for the AI buyer’s negotiations');
  // Made an admin on the server: coming back to the tab brings the page, after Prijschecker.
  f.control.role = 'admin';
  await act(async () => { window.dispatchEvent(new window.Event('focus')); });
  await nav.findByRole('button', { name: 'Gebruikers' });
  assert.deepEqual(nav.getAllByRole('button').map(button => button.getAttribute('title')), ['Dashboard', 'Producten', 'Prijschecker', 'Onderhandelingen', 'Gebruikers', 'Scrapers', 'Dealregels', 'Profiel']);
  await user.click(nav.getByRole('button', { name: 'Gebruikers' }));
  const heading = await screen.findByRole('heading', { level: 2, name: 'Iedereen met een account.' });
  assert.equal(document.activeElement, heading);
  assert.ok(screen.getByText('Beheer', { selector: '.context-label' }), 'the context label');
  assert.ok(screen.getByText('Beheer', { selector: '.nav-group .sidebar-label' }), 'the admin pages have their own group in the sidebar');
  assert.equal(nav.getByRole('button', { name: 'Gebruikers' }).getAttribute('aria-current'), 'page');
  await screen.findByRole('article', { name: 'anna@voorbeeld.nl' });
  // Another admin unblocked lisa: coming back to the tab looks again.
  f.admin.people.find(person => person.email === 'lisa@voorbeeld.nl')!.blocked_ms = null;
  await act(async () => { window.dispatchEvent(new window.Event('focus')); });
  await waitFor(() => assert.equal(within(screen.getByRole('article', { name: 'lisa@voorbeeld.nl' })).getByText(/^Actief/).textContent, 'Actief · Gebruiker'));
  // remove-admin: the page goes without asking for the accounts once more, and the dashboard comes back.
  f.control.role = 'user';
  const lists = () => f.requests.filter(r => r.path === '/api/admin/accounts').length, asked = lists();
  await act(async () => { window.dispatchEvent(new window.Event('focus')); });
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  assert.equal(nav.queryByRole('button', { name: 'Gebruikers' }), null);
  assert.equal(lists(), asked, 'a normal account never asks, also not right after remove-admin');
  cleanup();
  window.history.replaceState(null, '', '/en/');
  f.control.role = 'admin';
  render(<App api={f.api} pollInterval={25} />);
  await user.click(await screen.findByRole('button', { name: 'Users', exact: true }));
  await screen.findByRole('heading', { level: 2, name: 'Everyone with an account.' });
  assert.ok(await screen.findByText('Logged in on 2 browsers'));
});

test('Scrapers shows how many scrapers work, how full they are and what they search for, and resumes a stopped one', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; f.control.role = 'admin'; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={100000} />);
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  await user.click(within(screen.getByRole('navigation', { name: 'Hoofdmenu' })).getByRole('button', { name: 'Scrapers' }));
  await screen.findByRole('heading', { level: 2, name: 'Scrapers' });
  assert.ok(screen.getByText('Beheer', { selector: '.context-label' }));
  const page = within(await screen.findByRole('region', { name: 'Scrapers' }));
  const figure = (label: string) => page.getByText(label, { selector: 'dt' }).parentElement!.querySelector('dd')!.textContent;
  assert.equal(figure('Zoeken nu'), '2 van 3');
  assert.equal(figure('Producten'), '7 van 15');
  assert.equal(figure('Elk product om de'), '5 min');
  assert.equal(figure('Zoekopdrachten, 24 uur'), '412');
  // One block per scraper: the first is full and searching, the second has two places taken, the third waits its turn.
  const blocks = within(page.getByRole('list', { name: 'Hoe vol de scrapers zijn' })).getAllByRole('listitem');
  assert.deepEqual(blocks.map(block => block.querySelector('.scraper-name')!.textContent), ['scraper-1 · vol', 'scraper-2 · 2 van 5', 'scraper-3 · stand-by']);
  assert.deepEqual(blocks.map(block => block.querySelectorAll('.scraper-places .is-on, .scraper-places .is-now').length), [5, 2, 0]);
  assert.equal(blocks[0].querySelector('.scraper-doing')!.textContent, 'Zoekt PS5 Slim');
  assert.match(blocks[1].querySelector('.scraper-doing')!.textContent!, /^Zoekt weer over \d+ s$/);
  assert.equal(blocks[2].querySelector('.scraper-doing')!.textContent, 'Springt bij vanaf 11 producten');
  const rows = within(page.getByRole('table', { name: 'Waar ze op zoeken' })).getAllByRole('row').slice(1).map(row => Array.from(row.children, cell => cell.textContent));
  assert.deepEqual(rows.map(row => row.slice(0, 3)), [
    ['PS5 Slim', 'anna@voorbeeld.nl', 'Product'], ['Lego 10497', 'kees@voorbeeld.nl', 'Prijscheck'],
    ['iPhone 13', 'anna@voorbeeld.nl', 'Product'], ['Dyson V15', 'lisa@voorbeeld.nl', 'Product'],
  ]);
  assert.deepEqual(rows.map(row => row[3]), ['Nu · scraper-1', 'In de rij', 'over 3 min', 'Gepauzeerd']);
  assert.equal(page.queryByRole('button', { name: 'Hervat' }), null, 'nothing stopped, nothing to resume');

  // Fourteen products and the third scraper stopped: it keeps its place, so the two that work come late. Hervat starts it again.
  Object.assign(f.admin.scrapers, { working: 2, products: 14, capacity: 15, check_seconds: 420 });
  Object.assign(f.admin.scrapers.scrapers[1], { state: 'working', products: 5 });
  Object.assign(f.admin.scrapers.scrapers[2], { state: 'stopped', products: 4, reason: 'Marktplaats weigerde de zoekopdracht.' });
  cleanup();
  const { Scrapers } = await import('../src/Scrapers');
  render(<Scrapers api={f.api} online session={null} poll={100000} />);
  const late = within(await screen.findByRole('region', { name: 'Scrapers' }));
  await late.findByText('Elk product nu om de 7 min in plaats van 5.');
  assert.equal(late.getByText('Elk product om de', { selector: 'dt' }).parentElement!.className, 'is-late');
  assert.equal(late.getByText('Producten', { selector: 'dt' }).parentElement!.querySelector('dd')!.textContent, '14 van 15');
  assert.ok(late.getByText('scraper-3 · gestopt'));
  assert.ok(late.getByText('Marktplaats weigerde de zoekopdracht.'), 'why it stopped, once, beside Hervat');
  assert.ok(late.getByRole('list', { name: 'Gestopt' }));
  assert.equal(document.querySelectorAll('.scraper.is-stopped .scraper-places .is-on').length, 4, 'it keeps the places it holds');
  const asked = f.requests.length;
  Object.assign(f.admin.scrapers, { check_seconds: 300 });
  Object.assign(f.admin.scrapers.scrapers[2], { state: 'working', reason: '' });
  await user.click(late.getByRole('button', { name: 'Hervat' }));
  await late.findByText('De scrapers zoeken weer.');
  await waitFor(() => assert.equal(late.queryByRole('button', { name: 'Hervat' }), null));
  assert.deepEqual(f.requests.slice(asked).map(r => `${r.method} ${r.path}`), ['POST /api/resume', 'GET /api/admin/scrapers']);
  assert.equal(late.queryByText(/in plaats van/), null);
  // The server stops answering: what was there stays, with a line that says it is old.
  cleanup();
  let down = false;
  const flaky: API = (path, method, body) => down && path === '/api/admin/scrapers' ? Promise.reject(new APIError('Probeer het later opnieuw.', 500)) : f.api(path, method, body);
  render(<Scrapers api={flaky} online session={null} poll={20} />);
  const old = within(await screen.findByRole('region', { name: 'Scrapers' }));
  await old.findByText('scraper-1 · vol');
  down = true;
  await old.findByText('Bijwerken lukt nu niet; dit is de laatste stand. Probeer het later opnieuw.');
  assert.ok(old.getByText('scraper-1 · vol'));
  down = false;
  await waitFor(() => assert.equal(old.queryByText(/Bijwerken lukt nu niet/), null));
  // No longer an admin: the page empties and asks App to look at the session again.
  cleanup();
  let lost = 0, refused = false;
  const demoted: API = (path, method, body) => refused && path === '/api/admin/scrapers' ? Promise.reject(new APIError('Alleen een beheerder ziet dit.', 403, { code: 'web.admin_only' })) : f.api(path, method, body);
  render(<Scrapers api={demoted} online session={null} poll={20} roleLost={() => { lost++; }} />);
  const gone = within(await screen.findByRole('region', { name: 'Scrapers' }));
  await gone.findByText('scraper-1 · vol');
  refused = true;
  await waitFor(() => assert.equal(gone.queryByText('scraper-1 · vol'), null));
  assert.ok(lost > 0);
  assert.equal(gone.queryByText('anna@voorbeeld.nl'), null, 'no other account’s searches stay on screen');
});

test('Dealregels tries a changed rule on a product, shows what it does and saves it for everyone after asking', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; f.control.role = 'admin'; const user = userEvent.setup();
  const defaults: DealRules = {
    bid_from: false, fake_price_cents: 2500, compare: 'exact', min_comparables: 5, good_deal_percent: 15, too_good_percent: 40, count_promoted: false,
    fresh_minutes: 30, cheapest_rounds: true, wanted: ['gezocht'], wanted_text: ['ik zoek'], damage: ['defect', 'kapot'], rental: ['huur'], accessories_off: [], accessory_words: [],
    chance_days: 14, chance_offer_percent: 12, chance_floor_percent: 70,
  };
  let saved: DealRules = { ...defaults }, version = '';
  const page = (): DealRulesView => ({
    rules: saved, version, defaults, accessories: ['games', 'cases'],
    history: version ? [{ id: version, saved_ms: Date.now(), email: 'beheer@voorbeeld.nl', rules: saved }] : [],
    products: [{ id: 'w1', query: 'PS5', email: 'ik@voorbeeld.nl', enabled: true, listings: 613 }],
  });
  const trialOf = (rules: DealRules): Trial => ({
    seen: 613, product: 412, priced: rules.bid_from ? 249 : 0, deals: rules.bid_from ? 21 : 0, days: 7, per_day: rules.bid_from ? 3 : 0,
    effects: { bid_from: 151, fake_price: 37, groups: 3, groups_enough: rules.bid_from ? 3 : 0, good_deal: rules.bid_from ? 21 : 0, damage: rules.damage.includes('kapot') ? 13 : 1, fresh: 204 },
    words: { damage: { kapot: rules.damage.includes('kapot') ? 12 : 0, defect: 1 }, wanted: {}, wanted_text: {}, rental: {}, accessory_words: {} }, kinds: { games: 98 },
    examples: { 'damage:kapot': [{ id: 'm1', title: 'PS5 disc, verder niks kapot', url: 'https://www.marktplaats.nl/v/m1', price_cents: 35000, first_seen_ms: Date.now() }] },
    market: rules.bid_from ? { prices: [45000, 50000, 55000, 55000, 60000, 65000], median_cents: 55000 } : null,
  });
  const tried: DealRules[] = [], puts: unknown[] = [];
  const api: API = async <T,>(path: string, method = 'GET', body?: unknown): Promise<T> => {
    if (path === '/api/admin/deal-rules' && method === 'GET') return page() as T;
    if (path === '/api/admin/deal-rules/try') {
      const rules = (body as { rules: DealRules }).rules; tried.push(rules);
      return { product: 'w1', before: trialOf(saved), after: trialOf(rules), changes: { new: [], gone: [] }, products: [{ id: 'w1', query: 'PS5', before: trialOf(saved).per_day, after: trialOf(rules).per_day }] } as T;
    }
    if (path === '/api/admin/deal-rules' && method === 'PUT') {
      puts.push(body);
      const sent = body as { version: string; rules: DealRules };
      if (sent.version !== version) throw new APIError('Iemand anders heeft de dealregels net opgeslagen. Bekijk ze opnieuw.', 409, { code: 'rules.conflict' });
      saved = sent.rules; version = 'v1';
      return page() as T;
    }
    return f.api(path, method, body);
  };
  render(<App api={api} pollInterval={100000} />);
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  await user.click(within(screen.getByRole('navigation', { name: 'Hoofdmenu' })).getByRole('button', { name: 'Dealregels' }));
  await screen.findByRole('heading', { level: 2, name: 'Dealregels' });
  const region = within(await screen.findByRole('region', { name: 'Dealregels' }));
  const figure = (label: string) => region.getByText(label, { selector: '.rules-stats dt' }).parentElement!.querySelector('dd')!.textContent;
  await waitFor(() => assert.equal(figure('Gezien'), '613'));
  assert.equal(figure('Deals per dag'), '0');
  assert.ok(region.getByText('151 tellen niet mee'));
  assert.equal(region.queryByRole('region', { name: /wijziging/ }), null, 'no changes, no save bar');

  // Bieden vanaf counts: tried at once, the figures follow, and the bar says what it does.
  await user.click(region.getByRole('button', { name: 'Vaste prijs + Bieden vanaf' }));
  await waitFor(() => assert.equal(figure('Deals per dag'), '3 was 0'));
  assert.equal(tried.at(-1)!.bid_from, true);
  assert.ok(region.getByText('+151'));
  const bar = within(region.getByRole('region', { name: '1 wijziging' }));
  assert.match(bar.getByText('1 wijziging').parentElement!.textContent!, /deals per dag 0\s*→\s*3/);
  // Coming back to the window asks for the session again; the changes stay.
  const loads = () => f.requests.filter(r => r.path === '/api/session').length, before = loads();
  await act(async () => { window.dispatchEvent(new window.Event('focus')); document.dispatchEvent(new window.Event('visibilitychange')); });
  await waitFor(() => assert.ok(loads() > before));
  await new Promise(resolve => setTimeout(resolve, 50));
  assert.equal(region.getByRole('button', { name: 'Vaste prijs + Bieden vanaf' }).getAttribute('aria-pressed'), 'true');

  // A word list opens on its own page: each word with what it left out, and the titles.
  await user.click(region.getByRole('button', { name: 'Defect openen' }));
  await region.findByRole('heading', { level: 3, name: 'Defect' });
  assert.ok(region.getByText('PS5 disc, verder niks kapot'));
  await user.click(region.getByRole('button', { name: 'kapot weghalen' }));
  await waitFor(() => assert.deepEqual(tried.at(-1)!.damage, ['defect']));
  await user.type(region.getByRole('textbox', { name: 'Woord toevoegen' }), ' Werkt  Niet {Enter}');
  await waitFor(() => assert.deepEqual(tried.at(-1)!.damage, ['defect', 'werkt niet']));
  await user.click(region.getByRole('button', { name: 'Dealregels' }));
  await waitFor(() => assert.equal(document.activeElement?.textContent, 'Defect'));

  // Saving asks once more, with every change and what it does per product.
  await user.click(within(region.getByRole('region', { name: '2 wijzigingen' })).getByRole('button', { name: 'Opslaan voor iedereen' }));
  const dialog = within(document.querySelector('dialog.rules-confirm') as HTMLElement);
  assert.ok(dialog.getByText('Telt als prijs'));
  assert.ok(dialog.getByText('Defect'));
  assert.ok(dialog.getByText('+werkt niet · −kapot'));
  await user.click(dialog.getByRole('button', { name: 'Opslaan voor iedereen' }));
  await region.findByText('Opgeslagen. Elk product volgt ze vanaf zijn volgende check.');
  assert.deepEqual(puts.map(p => (p as { version: string }).version), ['']);
  assert.equal((puts[0] as { rules: DealRules }).rules.bid_from, true);
  await waitFor(() => assert.equal(region.queryByRole('region', { name: /wijziging/ }), null));
  assert.ok(region.getByText(/beheer@voorbeeld\.nl/));
});

test('Dealregels keeps its changes on top of a save someone else made meanwhile, and refuses a word the server would', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; f.control.role = 'admin'; const user = userEvent.setup();
  const defaults: DealRules = {
    bid_from: false, fake_price_cents: 2500, compare: 'exact', min_comparables: 5, good_deal_percent: 15, too_good_percent: 40, count_promoted: false,
    fresh_minutes: 30, cheapest_rounds: true, wanted: ['gezocht'], wanted_text: ['ik zoek'], damage: ['kapot'], rental: ['huur'], accessories_off: [], accessory_words: [],
    chance_days: 14, chance_offer_percent: 12, chance_floor_percent: 70,
  };
  let saved: DealRules = { ...defaults }, version = '';
  const puts: DealRules[] = [];
  const trial = (rules: DealRules): Trial => ({ seen: 10, product: 8, priced: 6, deals: rules.bid_from ? 2 : 0, days: 7, per_day: rules.bid_from ? 2 / 7 : 0,
    effects: {}, words: { wanted: {}, wanted_text: {}, damage: {}, rental: {}, accessory_words: {} }, kinds: {}, examples: {}, market: null });
  const api: API = async <T,>(path: string, method = 'GET', body?: unknown): Promise<T> => {
    if (path === '/api/admin/deal-rules' && method === 'GET') return { rules: saved, version, defaults, accessories: ['games'], history: [], products: [{ id: 'w1', query: 'PS5', email: 'ik@voorbeeld.nl', enabled: true, listings: 10 }] } as T;
    if (path === '/api/admin/deal-rules/try') {
      const rules = (body as { rules: DealRules }).rules;
      return { product: 'w1', before: trial(saved), after: trial(rules), changes: { new: [], gone: [] }, products: [] } as T;
    }
    if (path === '/api/admin/deal-rules' && method === 'PUT') {
      const sent = body as { version: string; rules: DealRules };
      if (sent.version !== version) throw new APIError('Iemand anders heeft de dealregels net opgeslagen. Bekijk ze opnieuw.', 409, { code: 'rules.conflict' });
      puts.push(sent.rules); saved = sent.rules; version = 'v' + puts.length;
      return { rules: saved, version, defaults, accessories: ['games'], history: [], products: [] } as T;
    }
    return f.api(path, method, body);
  };
  render(<App api={api} pollInterval={100000} />);
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  await user.click(within(screen.getByRole('navigation', { name: 'Hoofdmenu' })).getByRole('button', { name: 'Dealregels' }));
  const region = within(await screen.findByRole('region', { name: 'Dealregels' }));
  await region.findByText('Gezien', { selector: '.rules-stats dt' });
  await user.click(region.getByRole('button', { name: 'Vaste prijs + Bieden vanaf' }));

  // Another admin saves a stricter good deal in between.
  saved = { ...defaults, good_deal_percent: 20 }; version = 'other';
  await user.click(within(region.getByRole('region', { name: '1 wijziging' })).getByRole('button', { name: 'Opslaan voor iedereen' }));
  const dialog = within(document.querySelector('dialog.rules-confirm') as HTMLElement);
  await waitFor(() => assert.equal(dialog.getByRole('button', { name: 'Opslaan voor iedereen' }).hasAttribute('disabled'), false));
  await user.click(dialog.getByRole('button', { name: 'Opslaan voor iedereen' }));
  await dialog.findByText('Iemand anders heeft de dealregels net opgeslagen. Bekijk ze opnieuw.');
  // Their 20% now holds, and this page's change sits on top of it.
  await waitFor(() => assert.equal((region.getByRole('spinbutton', { name: 'Goede deal vanaf' }) as HTMLInputElement).value, '20'));
  assert.equal(region.getByRole('button', { name: 'Vaste prijs + Bieden vanaf' }).getAttribute('aria-pressed'), 'true');
  await waitFor(() => assert.equal(dialog.getByRole('button', { name: 'Opslaan voor iedereen' }).hasAttribute('disabled'), false));
  await user.click(dialog.getByRole('button', { name: 'Opslaan voor iedereen' }));
  await region.findByText('Opgeslagen. Elk product volgt ze vanaf zijn volgende check.');
  assert.deepEqual([puts.length, puts[0].bid_from, puts[0].good_deal_percent], [1, true, 20]);

  // A word the server wouldn't take is refused here, with why.
  await user.click(region.getByRole('button', { name: 'Defect openen' }));
  await user.type(await region.findByRole('textbox', { name: 'Woord toevoegen' }), 'ps5/ps4{Enter}');
  assert.ok(region.getByText('"ps5/ps4" kan geen woord in de lijst zijn: gebruik letters, cijfers en spaties.'));
  assert.equal(region.queryByRole('region', { name: /wijziging/ }), null, 'the list did not change');
});

test('Profiel is the third tab: the account page, with your own Telegram chat and Uitloggen', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; f.control.role = 'user'; const user = userEvent.setup();
  f.data.telegram = { ...f.data.telegram, ready: true, token_configured: true, token_state: 'saved', bot: 'MonitorBot' };
  f.setChat('linked', 'Sam');
  render(<App api={f.api} pollInterval={100000} />);
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  const nav = within(screen.getByRole('navigation', { name: 'Hoofdmenu' }));
  const profile = nav.getByRole('button', { name: 'Profiel' });
  assert.ok(profile.classList.contains('nav-profile'), 'a tab on phones only; the sidebar has the account menu');
  await user.click(profile);
  await screen.findByRole('heading', { level: 2, name: 'Profiel' });
  assert.equal(window.location.pathname, '/account');
  assert.equal(profile.getAttribute('aria-current'), 'page');
  const telegram = within(screen.getByRole('region', { name: 'Telegram' }));
  assert.ok(await telegram.findByText('Gekoppeld · Sam'));
  // A half-filled form keeps Uitloggen off, as in the account menu.
  await user.click(within(screen.getByRole('region', { name: 'Wachtwoord' })).getByRole('button', { name: 'Wijzigen' }));
  await user.type(screen.getByLabelText('Huidig wachtwoord'), 'x');
  const signOut = screen.getAllByRole('button', { name: 'Uitloggen' }).find(button => button.classList.contains('account-signout'))!;
  assert.equal((signOut as HTMLButtonElement).disabled, true);
  await user.clear(screen.getByLabelText('Huidig wachtwoord'));
  await waitFor(() => assert.equal((signOut as HTMLButtonElement).disabled, false));
  await user.click(signOut);
  await waitFor(() => assert.ok(f.requests.some(r => r.path === '/api/logout')));
  window.history.replaceState(null, '', '/');
});

test('a phone’s bottom bar keeps three tabs; the menu holds the other pages, the admin ones for admins only', async () => {
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; f.control.role = 'user'; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={100000} />);
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  const nav = within(screen.getByRole('navigation', { name: 'Hoofdmenu' }));
  // The sidebar lists every page; on a phone style.css hides the ones marked nav-more.
  assert.deepEqual(nav.getAllByRole('button').filter(button => !button.classList.contains('nav-more')).map(button => button.getAttribute('title')), ['Dashboard', 'Producten', 'Profiel']);
  let menu = await appMenu(user);
  assert.deepEqual(Array.from(document.querySelectorAll('.app-menu-places button'), button => button.textContent), ['Prijschecker']);
  await user.click(menu.getByRole('button', { name: 'Prijschecker' }));
  assert.equal(document.getElementById('app-menu'), null, 'the menu closes');
  await waitFor(() => assert.equal(nav.getByRole('button', { name: 'Prijschecker' }).getAttribute('aria-current'), 'page'));
  menu = await appMenu(user);
  assert.equal(menu.getByRole('button', { name: 'Prijschecker' }).getAttribute('aria-current'), 'page');
  // The page you're on: the menu closes and the focus goes back to its button, not to the body.
  await user.click(menu.getByRole('button', { name: 'Prijschecker' }));
  assert.equal(document.getElementById('app-menu'), null);
  assert.equal(document.activeElement, screen.getByRole('button', { name: /^Menu, / }));
  f.control.role = 'admin';
  await act(async () => { window.dispatchEvent(new window.Event('focus')); });
  await nav.findByRole('button', { name: 'Gebruikers' });
  assert.deepEqual(nav.getAllByRole('button').filter(button => !button.classList.contains('nav-more')).map(button => button.getAttribute('title')), ['Dashboard', 'Producten', 'Profiel'], 'an admin’s bar has three tabs too');
  menu = await appMenu(user);
  assert.deepEqual(Array.from(document.querySelectorAll('.app-menu-places button'), button => button.textContent), ['Prijschecker', 'Onderhandelingen', 'Gebruikers', 'Scrapers', 'Dealregels']);
  await user.click(menu.getByRole('button', { name: 'Gebruikers' }));
  await screen.findByRole('heading', { level: 2, name: 'Iedereen met een account.' });
  assert.equal(nav.getByRole('button', { name: 'Gebruikers' }).getAttribute('aria-current'), 'page');
});

test('the accounts: one row each, a search that filters as you type, a filter with counts, and the sign-ups that wait', async () => {
  const { user, row } = await usersPage();
  assert.deepEqual(screen.getAllByRole('article').map(article => article.getAttribute('aria-label')), ['nieuw@voorbeeld.nl', 'lisa@voorbeeld.nl', 'tim@voorbeeld.nl', 'anna@voorbeeld.nl', 'kees@voorbeeld.nl', 'ik@voorbeeld.nl']);
  assert.equal(screen.getByText('6 accounts').getAttribute('role'), 'status');
  // What a row says: the status as a dot and a word, the role, since when, the last sign-in, products and sessions.
  assert.equal(row('anna@voorbeeld.nl').getByText(/^Actief/).textContent, 'Actief · Gebruiker');
  assert.ok(row('anna@voorbeeld.nl').getByText(/^Lid sinds .+ · laatst ingelogd 3 uur geleden$/));
  assert.ok(row('anna@voorbeeld.nl').getByText('3 producten · 2 aan'));
  assert.ok(row('anna@voorbeeld.nl').getByText('Ingelogd in 2 browsers'));
  assert.equal(row('ik@voorbeeld.nl').getByRole('heading').textContent, 'ik@voorbeeld.nl jij', 'a quiet “jij” on your own');
  assert.equal(row('ik@voorbeeld.nl').getByText(/^Actief/).textContent, 'Actief · Beheerder');
  assert.equal(row('lisa@voorbeeld.nl').getByText(/^Geblokkeerd/).textContent, 'Geblokkeerd sinds 10 nov 2026 · Gebruiker');
  assert.equal(row('tim@voorbeeld.nl').getByText(/^Verwijderd/).textContent, 'Verwijderd op 9 nov 2026 · Gebruiker');
  assert.ok(row('nieuw@voorbeeld.nl').getByText(/ · nog niet ingelogd$/));
  assert.ok(row('nieuw@voorbeeld.nl').getByText('Geen producten'));
  assert.ok(row('nieuw@voorbeeld.nl').getByText('Nergens ingelogd'));
  assert.ok(row('nieuw@voorbeeld.nl').getByText('Nieuw e-mailadres wacht op bevestiging: ander@voorbeeld.nl'));
  const show = screen.getByLabelText('Toon') as HTMLSelectElement;
  assert.deepEqual(Array.from(show.options).map(option => option.textContent), ['Alle accounts (6)', 'Actief (4)', 'Geblokkeerd (1)', 'Verwijderd (1)', 'Beheerders (2)']);
  // The search, as you type; a waiting new address counts too.
  await user.type(screen.getByLabelText('Zoek op e-mailadres'), 'LI');
  assert.deepEqual(screen.getAllByRole('article').map(article => article.getAttribute('aria-label')), ['lisa@voorbeeld.nl']);
  assert.ok(screen.getByText('1 van 6 accounts'));
  await user.clear(screen.getByLabelText('Zoek op e-mailadres'));
  await user.type(screen.getByLabelText('Zoek op e-mailadres'), 'ander');
  assert.deepEqual(screen.getAllByRole('article').map(article => article.getAttribute('aria-label')), ['nieuw@voorbeeld.nl']);
  await user.clear(screen.getByLabelText('Zoek op e-mailadres'));
  for (const [value, emails] of [['active', ['nieuw@voorbeeld.nl', 'anna@voorbeeld.nl', 'kees@voorbeeld.nl', 'ik@voorbeeld.nl']], ['blocked', ['lisa@voorbeeld.nl']], ['deleted', ['tim@voorbeeld.nl']], ['admins', ['kees@voorbeeld.nl', 'ik@voorbeeld.nl']]] as const) {
    await user.selectOptions(show, value);
    assert.deepEqual(screen.getAllByRole('article').map(article => article.getAttribute('aria-label')), emails, value);
  }
  // Nothing found: one sentence and the way back.
  await user.type(screen.getByLabelText('Zoek op e-mailadres'), 'zzz');
  assert.equal(screen.queryAllByRole('article').length, 0);
  assert.ok(screen.getByText(/Geen account met “zzz” in het e-mailadres\./));
  await user.click(screen.getByRole('button', { name: 'Toon alle accounts' }));
  assert.equal(screen.getAllByRole('article').length, 6);
  assert.equal(show.value, 'all');
  assert.equal((screen.getByLabelText('Zoek op e-mailadres') as HTMLInputElement).value, '');
  // Below the list: the sign-ups that wait, read only; the search finds them too.
  const pending = within(screen.getByRole('region', { name: /^Nog niet bevestigd/ }));
  assert.equal(pending.getByRole('heading').textContent, 'Nog niet bevestigd 2');
  assert.deepEqual(pending.getAllByRole('listitem').map(item => item.firstElementChild?.textContent), ['bram@voorbeeld.nl', 'anouk@voorbeeld.nl']);
  assert.ok(pending.getByText(/^aangemeld 20 min geleden · verloopt /));
  assert.equal(pending.queryAllByRole('button').length, 0, 'nothing to do with them here');
  await user.type(screen.getByLabelText('Zoek op e-mailadres'), 'bram');
  assert.deepEqual(pending.getAllByRole('listitem').map(item => item.firstElementChild?.textContent), ['bram@voorbeeld.nl']);
});

test('each action calls its route, asks first where it should, and the row shows the account the server sends back', async () => {
  const { user, row, menu, item, actions } = await usersPage();
  const anna = 'anna@voorbeeld.nl';
  // Resetlink sturen acts at once and says so; focus goes back to the ⋯.
  await user.click(menu(anna));
  await user.click(item(anna, 'Resetlink sturen'));
  const sent = await screen.findByText('Resetlink gestuurd naar anna@voorbeeld.nl.');
  assert.equal(sent.parentElement?.getAttribute('role'), 'status', 'a screen reader hears it');
  await waitFor(() => assert.equal(document.activeElement, menu(anna)));
  // Overal uitloggen asks first, on Annuleren; Annuleren sends nothing.
  await user.click(menu(anna));
  await user.click(item(anna, 'Overal uitloggen…'));
  let dialog = within(await screen.findByRole('dialog', { name: 'Overal uitloggen?' }));
  assert.equal(document.activeElement, dialog.getByRole('button', { name: 'Annuleren' }));
  assert.ok(dialog.getByText('anna@voorbeeld.nl wordt uitgelogd in 2 browsers. Inloggen kan daarna gewoon weer.'));
  await user.click(dialog.getByRole('button', { name: 'Annuleren' }));
  assert.equal(screen.queryByRole('dialog'), null);
  await waitFor(() => assert.equal(document.activeElement, menu(anna)));
  assert.equal(actions().length, 1);
  await user.click(item(anna, 'Overal uitloggen…'));
  dialog = within(await screen.findByRole('dialog', { name: 'Overal uitloggen?' }));
  await user.click(dialog.getByRole('button', { name: 'Overal uitloggen' }));
  await screen.findByText('anna@voorbeeld.nl is overal uitgelogd.');
  assert.equal(screen.queryByRole('dialog'), null);
  assert.ok(row(anna).getByText('Nergens ingelogd'));
  assert.equal(item(anna, 'Overal uitloggen…').disabled, true);
  assert.equal(reasonOf(item(anna, 'Overal uitloggen…')), 'Dit account is nergens ingelogd.');
  // Blokkeren asks; then the row says since when, and Deblokkeren acts at once.
  await user.click(item(anna, 'Blokkeren…'));
  dialog = within(await screen.findByRole('dialog', { name: 'Account blokkeren?' }));
  assert.equal(document.activeElement, dialog.getByRole('button', { name: 'Annuleren' }));
  assert.ok(dialog.getByText('anna@voorbeeld.nl wordt overal uitgelogd en kan niet meer inloggen, tot je het deblokkeert.'));
  await user.click(dialog.getByRole('button', { name: 'Blokkeren' }));
  await screen.findByText('anna@voorbeeld.nl is geblokkeerd en kan niet meer inloggen.');
  assert.match(row(anna).getByText(/^Geblokkeerd/).textContent ?? '', /^Geblokkeerd sinds .+ · Gebruiker$/);
  assert.equal(item(anna, 'Resetlink sturen').disabled, true);
  assert.equal(reasonOf(item(anna, 'Resetlink sturen')), 'Een geblokkeerd account krijgt geen resetlink.');
  assert.equal(screen.getByLabelText('Toon').querySelector('option[value="blocked"]')?.textContent, 'Geblokkeerd (2)', 'the counts follow');
  await user.click(item(anna, 'Deblokkeren'));
  await screen.findByText('anna@voorbeeld.nl is gedeblokkeerd en kan weer inloggen.');
  assert.equal(row(anna).getByText(/^Actief/).textContent, 'Actief · Gebruiker');
  assert.ok(item(anna, 'Blokkeren…'));
  // Account verwijderen asks for the admin's own password and says what happens.
  await user.click(item(anna, 'Account verwijderen…'));
  dialog = within(await screen.findByRole('dialog', { name: 'Account verwijderen?' }));
  assert.equal(document.activeElement, dialog.getByRole('button', { name: 'Annuleren' }));
  assert.ok(dialog.getByText('De producten van anna@voorbeeld.nl worden gearchiveerd, alle sessies stoppen en het account krijgt een mail.'));
  assert.ok(dialog.getByText('De gegevens blijven bewaard. Wie binnen 30 dagen weer inlogt, kan het account herstellen.'));
  assert.equal((document.querySelector('#user-dialog input[autocomplete="username"]') as HTMLInputElement).value, 'ik@voorbeeld.nl', 'password managers fill the admin’s own');
  const remove = dialog.getByRole('button', { name: 'Account verwijderen' }) as HTMLButtonElement;
  assert.equal(remove.disabled, true, 'it waits for the password');
  // A wrong password: under the field, and the dialog stays.
  await user.type(dialog.getByLabelText('Jouw wachtwoord'), 'verkeerd wachtwoord');
  await user.click(remove);
  assert.equal((await dialog.findByRole('alert')).textContent, 'Dit wachtwoord klopt niet.');
  const password = dialog.getByLabelText('Jouw wachtwoord');
  assert.equal(password.getAttribute('aria-invalid'), 'true');
  assert.equal(password.getAttribute('aria-describedby'), 'user-dialog-error user-dialog-password-note');
  await waitFor(() => assert.equal(document.activeElement, password));
  assert.ok(screen.getByRole('dialog', { name: 'Account verwijderen?' }));
  assert.equal(screen.queryByText(/is verwijderd en kreeg een mail/), null);
  await user.clear(password);
  await user.type(password, 'correct horse battery');
  await user.click(remove);
  await screen.findByText('anna@voorbeeld.nl is verwijderd en kreeg een mail. Wie binnen 30 dagen weer inlogt, kan het account herstellen.');
  assert.equal(screen.queryByRole('dialog'), null);
  assert.match(row(anna).getByText(/^Verwijderd/).textContent ?? '', /^Verwijderd op .+ · Gebruiker$/);
  assert.ok(row(anna).getByText('Geen producten'));
  await waitFor(() => assert.equal(document.activeElement, menu(anna)));
  assert.deepEqual(actions(), [['u2/reset', {}], ['u2/sign-out', {}], ['u2/block', {}], ['u2/unblock', {}], ['u2/delete', { password: 'verkeerd wachtwoord' }], ['u2/delete', { password: 'correct horse battery' }]]);
});

test('what the server would refuse is off in the ⋯ menu, with the reason in words, once', async () => {
  const { item, row } = await usersPage();
  const four = ['Overal uitloggen…', 'Resetlink sturen', 'Blokkeren…', 'Account verwijderen…'];
  // Yourself: you do that on the account page. The role dialog still opens.
  for (const name of four) {
    assert.equal(item('ik@voorbeeld.nl', name).disabled, true, name);
    assert.equal(reasonOf(item('ik@voorbeeld.nl', name)), 'Dit ben jij. Je eigen account beheer je op je accountpagina.');
  }
  assert.equal(row('ik@voorbeeld.nl').getAllByText('Dit ben jij. Je eigen account beheer je op je accountpagina.').length, 1);
  assert.equal(item('ik@voorbeeld.nl', 'Rol wijzigen…').disabled, false);
  // Another admin: signing out works; the rest waits for remove-admin.
  assert.equal(item('kees@voorbeeld.nl', 'Overal uitloggen…').disabled, false);
  for (const name of four.slice(1)) {
    assert.equal(item('kees@voorbeeld.nl', name).disabled, true, name);
    assert.equal(reasonOf(item('kees@voorbeeld.nl', name)), 'Resetten, blokkeren en verwijderen kan bij een beheerder pas na remove-admin.');
  }
  // Deleted: nothing to do any more.
  for (const name of four) assert.equal(reasonOf(item('tim@voorbeeld.nl', name)), 'Dit account is verwijderd.', name);
  // Blocked: no reset link; Deblokkeren instead of Blokkeren; signed in nowhere.
  assert.equal(reasonOf(item('lisa@voorbeeld.nl', 'Resetlink sturen')), 'Een geblokkeerd account krijgt geen resetlink.');
  assert.equal(item('lisa@voorbeeld.nl', 'Deblokkeren').disabled, false);
  assert.equal(row('lisa@voorbeeld.nl').queryByRole('button', { name: 'Blokkeren…' }), null);
  assert.equal(reasonOf(item('lisa@voorbeeld.nl', 'Overal uitloggen…')), 'Dit account is nergens ingelogd.');
  assert.equal(item('lisa@voorbeeld.nl', 'Account verwijderen…').disabled, false);
  // A normal account that is signed in: everything is on.
  for (const name of [...four, 'Rol wijzigen…']) {
    assert.equal(item('anna@voorbeeld.nl', name).disabled, false, name);
    assert.equal(item('anna@voorbeeld.nl', name).getAttribute('aria-describedby'), null);
  }
});

test('a refusal shows the server’s words, and a page that was behind looks again', async () => {
  const { user, item, row, admin, control } = await usersPage();
  control.resetRecent = true;
  await user.click(item('anna@voorbeeld.nl', 'Resetlink sturen'));
  assert.equal((await screen.findByRole('alert')).textContent, 'Dit account kreeg het afgelopen uur al 3 resetlinks. Probeer het later opnieuw.');
  assert.equal(screen.queryByText(/Resetlink gestuurd/), null);
  // Made an admin on the server meanwhile: the dialog closes, the page says why and catches up.
  admin.people.find(person => person.email === 'anna@voorbeeld.nl')!.role = 'admin';
  await user.click(item('anna@voorbeeld.nl', 'Blokkeren…'));
  await user.click(within(await screen.findByRole('dialog', { name: 'Account blokkeren?' })).getByRole('button', { name: 'Blokkeren' }));
  assert.equal((await screen.findByRole('alert')).textContent, 'Maak dit account eerst weer gewone gebruiker met remove-admin op de server.');
  assert.equal(screen.queryByRole('dialog'), null);
  await waitFor(() => assert.equal(row('anna@voorbeeld.nl').getByText(/^Actief/).textContent, 'Actief · Beheerder'));
  assert.equal(item('anna@voorbeeld.nl', 'Blokkeren…').disabled, true);
});

test('the other refusals: the page’s own for a missing APP_URL or a lost connection, the field’s for too many tries, and an account gone meanwhile', async () => {
  let refusal: Error | null = null;
  const { user, item, menu, admin, requests } = await usersPage(api => (path, method, body) => refusal && path.startsWith('/api/admin/accounts/') ? Promise.reject(refusal) : api(path, method, body));
  const lists = () => requests.filter(r => r.path === '/api/admin/accounts').length, loaded = lists();
  // No APP_URL on the server: the page says so, and has nothing to catch up on.
  refusal = new APIError('Resetlinks sturen werkt nu niet: APP_URL is niet ingesteld op de server.', 503, { code: 'admin.reset_unavailable' });
  await user.click(item('anna@voorbeeld.nl', 'Resetlink sturen'));
  assert.equal((await screen.findByRole('alert')).textContent, 'Resetlinks sturen werkt nu niet: APP_URL is niet ingesteld op de server.');
  assert.equal(lists(), loaded);
  // The browser's own words stay out.
  refusal = new TypeError('Failed to fetch');
  await user.click(item('anna@voorbeeld.nl', 'Resetlink sturen'));
  await waitFor(() => assert.equal(screen.getByRole('alert').textContent, 'Er ging iets mis. Probeer het opnieuw.'));
  // Too many tries: under the field, and the dialog stays. Annuleren takes the password along.
  refusal = new APIError('Te veel pogingen. Wacht een minuut en probeer het opnieuw.', 429, { code: 'web.signin_limit' });
  await user.click(item('anna@voorbeeld.nl', 'Account verwijderen…'));
  let dialog = within(await screen.findByRole('dialog', { name: 'Account verwijderen?' }));
  await user.type(dialog.getByLabelText('Jouw wachtwoord'), 'correct horse battery{Enter}');
  assert.equal((await dialog.findByRole('alert')).textContent, 'Te veel pogingen. Wacht een minuut en probeer het opnieuw.');
  assert.equal(dialog.getByLabelText('Jouw wachtwoord').getAttribute('aria-invalid'), 'true');
  await user.click(dialog.getByRole('button', { name: 'Annuleren' }));
  await waitFor(() => assert.equal(document.activeElement, menu('anna@voorbeeld.nl')));
  await user.click(item('anna@voorbeeld.nl', 'Account verwijderen…'));
  dialog = within(await screen.findByRole('dialog', { name: 'Account verwijderen?' }));
  assert.equal((dialog.getByLabelText('Jouw wachtwoord') as HTMLInputElement).value, '', 'no password is kept');
  assert.equal(dialog.queryByRole('alert'), null);
  // Gone meanwhile: the dialog closes, the page says so and looks again.
  refusal = null;
  admin.people = admin.people.filter(person => person.email !== 'anna@voorbeeld.nl');
  await user.type(dialog.getByLabelText('Jouw wachtwoord'), 'correct horse battery{Enter}');
  assert.equal((await screen.findByRole('alert')).textContent, 'Dit account bestaat niet (meer).');
  assert.equal(screen.queryByRole('dialog'), null);
  await waitFor(() => assert.equal(screen.queryByRole('article', { name: 'anna@voorbeeld.nl' }), null));
  assert.ok(screen.getByText('5 accounts'));
});

test('deleting a blocked account says it comes back only once it is unblocked', async () => {
  const { user, item } = await usersPage();
  await user.click(item('lisa@voorbeeld.nl', 'Account verwijderen…'));
  const dialog = within(await screen.findByRole('dialog', { name: 'Account verwijderen?' }));
  assert.ok(dialog.getByText('De gegevens blijven bewaard. Herstellen kan pas als je het account deblokkeert.'));
  await user.type(dialog.getByLabelText('Jouw wachtwoord'), 'correct horse battery{Enter}');
  assert.ok(await screen.findByText('lisa@voorbeeld.nl is verwijderd en kreeg een mail. Herstellen kan pas als je het account deblokkeert.'));
});

test('Rol wijzigen shows the exact command for the server, with a copy button, and changes nothing here', async () => {
  const { user, item, menu, actions } = await usersPage();
  await user.click(item('anna@voorbeeld.nl', 'Rol wijzigen…'));
  let dialog = within(await screen.findByRole('dialog', { name: 'Rol wijzigen' }));
  assert.ok(dialog.getByText('anna@voorbeeld.nl is gebruiker. Beheerder maken doe je op de server, met dit commando:'));
  assert.ok(dialog.getByText('docker compose run --rm migrate make-admin anna@voorbeeld.nl'));
  assert.ok(dialog.getByText('Rollen veranderen alleen daar, zodat een gestolen sessie geen beheerders kan maken.'));
  const copy = dialog.getByRole('button', { name: 'Kopiëren' });
  assert.equal(document.activeElement, copy);
  await user.click(copy);
  assert.equal(await window.navigator.clipboard.readText(), 'docker compose run --rm migrate make-admin anna@voorbeeld.nl');
  await dialog.findByRole('button', { name: 'Gekopieerd' });
  assert.ok(dialog.getByText('Het commando is gekopieerd.'));
  await user.click(dialog.getByRole('button', { name: 'Sluiten' }));
  assert.equal(screen.queryByRole('dialog'), null);
  await waitFor(() => assert.equal(document.activeElement, menu('anna@voorbeeld.nl')));
  // An admin gets remove-admin, which keeps the last admin.
  await user.click(item('kees@voorbeeld.nl', 'Rol wijzigen…'));
  dialog = within(await screen.findByRole('dialog', { name: 'Rol wijzigen' }));
  assert.ok(dialog.getByText('docker compose run --rm migrate remove-admin kees@voorbeeld.nl'));
  assert.ok(dialog.getByText('remove-admin weigert de laatste beheerder.'));
  await user.click(dialog.getByRole('button', { name: 'Sluiten' }));
  // make-admin refuses a deleted account, so the dialog says so.
  await user.click(item('tim@voorbeeld.nl', 'Rol wijzigen…'));
  dialog = within(await screen.findByRole('dialog', { name: 'Rol wijzigen' }));
  assert.ok(dialog.getByText(/^make-admin weigert een verwijderd account/));
  await user.click(dialog.getByRole('button', { name: 'Sluiten' }));
  assert.deepEqual(actions(), [], 'a role never changes from the page');
  // An address a shell would read is quoted.
  const { roleCommand } = await import('../src/Users');
  const odd = { ...fixture().admin.people[0], email: "o'neil@voorbeeld.nl" };
  assert.equal(roleCommand(odd), "docker compose run --rm migrate make-admin 'o'\\''neil@voorbeeld.nl'");
});

test('the accounts page says it is loading, and offers Vernieuwen when the list didn’t load', async () => {
  const f = fixture(), user = userEvent.setup();
  let mode: 'hold' | 'fail' | 'ok' = 'hold', release = () => {};
  const api: API = (path, method, body) => {
    if (path !== '/api/admin/accounts' || mode === 'ok') return f.api(path, method, body);
    if (mode === 'fail') return Promise.reject(new APIError('De server is even weg.', 503, {}));
    return new Promise((_, reject) => { release = () => reject(new TypeError('Failed to fetch')); });
  };
  render(<App api={api} pollInterval={100000} />);
  await user.click(await screen.findByRole('button', { name: 'Gebruikers', exact: true }));
  assert.equal(screen.getByText('Accounts laden…').getAttribute('role'), 'status');
  await act(async () => release());
  // The browser's own words stay out; the server's come along.
  assert.equal((await screen.findByRole('alert')).textContent, 'De accounts zijn niet geladen.');
  mode = 'fail';
  await user.click(screen.getByRole('button', { name: 'Vernieuwen' }));
  await waitFor(() => assert.equal(screen.getByRole('alert').textContent, 'De accounts zijn niet geladen. De server is even weg.'));
  mode = 'ok';
  await user.click(screen.getByRole('button', { name: 'Vernieuwen' }));
  await screen.findByRole('article', { name: 'anna@voorbeeld.nl' });
  assert.equal(screen.queryByRole('alert'), null);
});

test('a blocked account that logs in sees the server’s words and stays on the log-in page', async () => {
  window.history.replaceState(null, '', '/inloggen');
  const f = fixture(); f.control.requireSignIn = true; f.control.blocked = true; f.control.role = 'user'; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { name: 'Welkom terug' });
  await user.type(screen.getByLabelText('E-mail'), 'ik@voorbeeld.nl');
  await user.type(screen.getByLabelText('Wachtwoord'), 'correct horse battery{Enter}');
  assert.equal((await screen.findByRole('alert')).textContent, 'Dit account is geblokkeerd. Denk je dat dit niet klopt? Neem contact met ons op.');
  assert.equal(window.location.pathname, '/inloggen');
  assert.equal(screen.queryByRole('heading', { name: 'Je account is verwijderd' }), null, 'not mistaken for a deleted account');
  assert.equal(screen.queryByText(/Je sessie is verlopen/), null, 'nor for an expired session');
  assert.ok(screen.getByRole('button', { name: 'Inloggen' }), 'the form stays, to try again');
});

// Email off (MAIL_ENABLED=false): /api/session says "mail": false. With email
// on, the tests above show nothing changed.
test('with email off, sign-up signs in at once and tracks the typed product, without a word about a code', async () => {
  window.history.replaceState(null, '', '/account-maken?mcp=0&zoek=' + encodeURIComponent('Mac mini M4 onder €400'));
  const f = fixture(); f.control.requireSignIn = true; f.control.mail = false; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { name: 'Account maken' });
  assert.equal(screen.queryByText('We sturen je een code om je e-mailadres te bevestigen.'), null);
  assert.equal(screen.queryByText(/code/i), null, 'no code is promised');
  assert.ok(screen.getByText('“Mac mini M4 onder €400”'), 'the typed product comes along');
  assert.ok(screen.getByRole('list', { name: 'Stap 2 van 2' }), 'the trail stays');
  await user.type(screen.getByLabelText('E-mail'), 'ann@example.com');
  await user.type(screen.getByLabelText('Wachtwoord'), 'long enough pw{Enter}');
  await screen.findByText(/Je volgt nu “Mac mini M4” tot €\s400/);
  assert.equal(window.location.pathname, '/', 'the dashboard comes next');
  assert.equal(screen.queryByRole('heading', { name: 'Check je mail' }), null);
  assert.deepEqual(f.requests.find(r => r.path === '/api/signup')?.body, { email: 'ann@example.com', password: 'long enough pw', prompt: 'Mac mini M4 onder €400', mcp: false });
  assert.equal(f.requests.some(r => r.path.startsWith('/api/signup/')), false, 'no code and no link');
  assert.deepEqual(f.requests.find(r => r.path === '/api/track')?.body, { prompt: 'Mac mini M4 onder €400' });
  assert.ok(screen.getByText('ann@example.com'));
});
test('with email off, an MCP sign-up goes on to /koppelen, an address that has an account says so, and English stays English', async () => {
  window.history.replaceState(null, '', '/account-maken?mcp=1');
  const f = fixture(); f.control.requireSignIn = true; f.control.mail = false; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { name: 'Account maken' });
  assert.ok(screen.getByRole('list', { name: 'Stap 2 van 3' }));
  await user.type(screen.getByLabelText('E-mail'), 'ik@voorbeeld.nl');
  await user.type(screen.getByLabelText('Wachtwoord'), 'long enough pw{Enter}');
  assert.equal((await screen.findByRole('alert')).textContent, 'Er is al een account met dit e-mailadres. Log in.');
  assert.equal(window.location.pathname, '/account-maken', 'still signed out');
  await user.clear(screen.getByLabelText('E-mail'));
  await user.type(screen.getByLabelText('E-mail'), 'ann@example.com{Enter}');
  await screen.findByRole('heading', { name: 'Koppel MCP' });
  assert.equal(window.location.pathname, '/koppelen');
  assert.deepEqual(f.requests.filter(r => r.path === '/api/signup').map(r => [r.body.email, r.body.mcp]), [['ik@voorbeeld.nl', true], ['ann@example.com', true]]);
  cleanup();
  // In English: the account gets the page's language, which is remembered, and the app opens in it.
  document.cookie = 'lang=nl; Path=/';
  window.history.replaceState(null, '', '/en/sign-up?mcp=0');
  const g = fixture(); g.control.requireSignIn = true; g.control.mail = false;
  render(<App api={g.api} pollInterval={25} />);
  await screen.findByRole('heading', { name: 'Create an account' });
  assert.equal(screen.queryByText('We’ll send you a code to confirm your email address.'), null);
  await user.type(screen.getByLabelText('Email'), 'ann@example.com');
  await user.type(screen.getByLabelText('Password'), 'long enough pw{Enter}');
  await waitFor(() => assert.equal(window.location.pathname, '/en/'));
  assert.match(document.cookie, /(^|; )lang=en(;|$)/, 'the account’s language is remembered');
  await screen.findByText('ann@example.com');
});
test('with email off, the log-in page has no Vergeten?, and the password page sends people to Contact', async () => {
  window.history.replaceState(null, '', '/inloggen');
  const f = fixture(); f.control.requireSignIn = true; f.control.mail = false; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { name: 'Welkom terug' });
  assert.equal(screen.queryByRole('link', { name: 'Vergeten?' }), null);
  assert.ok(screen.getByLabelText('Wachtwoord'), 'the form is as before');
  cleanup();
  window.history.replaceState(null, '', '/wachtwoord-vergeten');
  // Opened directly, the page waits for the session: the form doesn't flash by.
  const slow = slowSession(f.api);
  render(<App api={slow.api} pollInterval={25} />);
  assert.equal(screen.queryByLabelText('E-mail'), null, 'no form while the session loads');
  assert.equal(screen.queryByText(/We sturen je een link/), null);
  await slow.release();
  await screen.findByText('Een resetlink per e-mail sturen kan nog niet. Neem contact met ons op, dan helpen we je verder.');
  const heading = screen.getByRole('heading', { level: 1, name: 'Wachtwoord vergeten?' });
  assert.equal(document.activeElement, heading);
  assert.equal(screen.queryByLabelText('E-mail'), null, 'no form');
  assert.equal(screen.queryByRole('button', { name: 'Stuur de link' }), null);
  assert.ok(screen.getByText('Geen zorgen.'), 'a panel that doesn’t say to check the mail');
  assert.equal(screen.queryByText(/Even je mail checken/), null);
  const contact = screen.getByRole('link', { name: 'Neem contact op' });
  assert.equal(contact.getAttribute('href'), '/contact');
  assert.equal(f.requests.some(r => r.path === '/api/password-reset'), false);
  // Contact leaves out the reset link, which would only lead back here.
  await user.click(contact);
  await screen.findByRole('heading', { level: 1, name: 'Contact' });
  assert.equal(screen.getByRole('link', { name: 'accountpagina' }).getAttribute('href'), '/account');
  assert.equal(screen.queryByRole('link', { name: 'nieuw wachtwoord aanvragen' }), null);
  cleanup();
  window.history.replaceState(null, '', '/en/forgot-password');
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByText('We can’t send a reset link by email yet. Contact us and we’ll help you out.');
  assert.equal(screen.getByRole('link', { name: 'Contact us' }).getAttribute('href'), '/en/contact');
});
test('a 503 mail.off on the password page shows the server’s words in place of the form', async () => {
  window.history.replaceState(null, '', '/wachtwoord-vergeten');
  const f = fixture(); f.control.requireSignIn = true; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 1, name: 'Wachtwoord vergeten?' });
  await user.type(screen.getByLabelText('E-mail'), 'ik@voorbeeld.nl');
  // The server switched email off after the page loaded.
  f.control.mail = false;
  await user.click(screen.getByRole('button', { name: 'Stuur de link' }));
  await screen.findByText('De server stuurt nog geen e-mail.');
  assert.equal(screen.queryByLabelText('E-mail'), null, 'the form has gone');
  assert.equal(screen.queryByRole('heading', { name: 'Check je mail' }), null);
  assert.equal(document.activeElement, screen.getByRole('heading', { level: 1, name: 'Wachtwoord vergeten?' }));
  assert.equal(screen.getByRole('link', { name: 'Neem contact op' }).getAttribute('href'), '/contact');
});
test('with email off, the account page has no Wijzigen for the address, one that waits can still be withdrawn, and a delete promises no mail', async () => {
  window.history.replaceState(null, '', '/inloggen');
  const f = fixture(); f.control.requireSignIn = true; f.control.role = 'user'; f.control.mail = false;
  f.control.pending = { email: 'nieuw@voorbeeld.nl', expires_at: new Date(Date.now() + 86400000).toISOString() };
  const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await user.type(await screen.findByLabelText('E-mail'), 'ik@voorbeeld.nl');
  await user.type(screen.getByLabelText('Wachtwoord'), 'correct horse battery{Enter}');
  await screen.findByRole('region', { name: 'Overzicht voor PS5' });
  // The log-in's answer doesn't say whether email is on: what /api/session said stays.
  await user.click((await appMenu(user)).getByRole('link', { name: 'Profiel' }));
  await screen.findByRole('heading', { level: 2, name: 'Profiel' });
  const card = within(screen.getByRole('region', { name: 'E-mailadres' }));
  assert.equal(card.queryByRole('button', { name: 'Wijzigen' }), null);
  assert.ok(card.getByText('Wijzigen kan binnenkort weer.'));
  assert.ok(within(screen.getByRole('region', { name: 'Wachtwoord' })).getByRole('button', { name: 'Wijzigen' }), 'the password changes as before');
  await card.findByText(/^Wacht op bevestiging van nieuw@voorbeeld\.nl\./);
  assert.equal(card.queryByRole('button', { name: 'Opnieuw sturen' }), null, 'nothing can be sent again');
  await user.click(card.getByRole('button', { name: 'Intrekken' }));
  await card.findByText('Je wijziging is ingetrokken. Je e-mailadres blijft hetzelfde.');
  assert.equal(card.queryByText(/Wacht op bevestiging/), null);
  assert.equal(document.activeElement, card.getByRole('heading', { name: 'E-mailadres' }), 'Intrekken went: focus goes to the card');
  assert.deepEqual(f.requests.filter(r => r.path.startsWith('/api/account/email')).map(r => r.path), ['/api/account/email/cancel']);
  // The page after a delete doesn't say a confirmation went out.
  await user.click(screen.getByRole('button', { name: 'Account verwijderen…' }));
  const dialog = within(await screen.findByRole('dialog', { name: 'Account verwijderen?' }));
  await user.type(dialog.getByLabelText('Wachtwoord'), 'correct horse battery');
  await user.click(dialog.getByRole('button', { name: 'Account verwijderen' }));
  await screen.findByRole('heading', { level: 1, name: 'Je account is verwijderd' });
  assert.ok(screen.getByText('Je product is gestopt en je bent overal uitgelogd.'));
  assert.equal(screen.queryByText(/We stuurden een bevestiging/), null);
  assert.equal(screen.queryByText(/Even je mail checken/), null);
  assert.ok(screen.getByText('Tot ziens.'));
});
test('a 503 mail.off on the account page shows the server’s words in the email card', async () => {
  window.history.replaceState(null, '', '/account');
  const f = fixture(); f.control.requireSignIn = true; f.control.signedIn = true; f.control.role = 'user';
  f.control.pending = { email: 'ander@voorbeeld.nl', expires_at: new Date(Date.now() + 86400000).toISOString() };
  const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 2, name: 'Profiel' });
  const card = within(screen.getByRole('region', { name: 'E-mailadres' }));
  await card.findByText(/^Wacht op bevestiging van ander@voorbeeld\.nl\./);
  // The server switched email off after the page loaded.
  f.control.mail = false;
  await user.click(card.getByRole('button', { name: 'Opnieuw sturen' }));
  assert.equal((await card.findByRole('alert')).textContent, 'De server stuurt nog geen e-mail.');
  assert.ok(card.getByText(/^Wacht op bevestiging/), 'the address still waits');
  await user.click(card.getByRole('button', { name: 'Wijzigen' }));
  await user.type(screen.getByLabelText('Nieuw e-mailadres'), 'nieuw@voorbeeld.nl');
  await user.type(screen.getByLabelText('Huidig wachtwoord'), 'correct horse battery');
  await user.click(card.getByRole('button', { name: 'Stuur bevestigingslink' }));
  assert.equal((await card.findByRole('alert')).textContent, 'De server stuurt nog geen e-mail.');
  assert.equal(screen.getByLabelText('Nieuw e-mailadres').getAttribute('aria-invalid'), null, 'not about the address');
  assert.equal(screen.getByLabelText('Huidig wachtwoord').getAttribute('aria-invalid'), null, 'nor about the password');
});
test('with email off, Resetlink sturen is off with the reason in words, and deleting says no mail goes out', async () => {
  const { user, item, row, actions } = await usersPage(undefined, f => { f.control.mail = false; });
  const anna = 'anna@voorbeeld.nl';
  assert.equal(item(anna, 'Resetlink sturen').disabled, true);
  assert.equal(reasonOf(item(anna, 'Resetlink sturen')), 'E-mail staat nog uit.');
  assert.equal(row(anna).getAllByText('E-mail staat nog uit.').length, 1);
  for (const name of ['Overal uitloggen…', 'Blokkeren…', 'Rol wijzigen…', 'Account verwijderen…']) assert.equal(item(anna, name).disabled, false, name);
  // Where something else stops the reset, that reason stays the only one.
  assert.equal(reasonOf(item('lisa@voorbeeld.nl', 'Resetlink sturen')), 'Een geblokkeerd account krijgt geen resetlink.');
  assert.equal(reasonOf(item('kees@voorbeeld.nl', 'Resetlink sturen')), 'Resetten, blokkeren en verwijderen kan bij een beheerder pas na remove-admin.');
  assert.equal(reasonOf(item('tim@voorbeeld.nl', 'Resetlink sturen')), 'Dit account is verwijderd.');
  assert.equal(screen.getAllByText('E-mail staat nog uit.').length, 2, 'anna and nieuw');
  await user.click(item(anna, 'Account verwijderen…'));
  const dialog = within(await screen.findByRole('dialog', { name: 'Account verwijderen?' }));
  assert.ok(dialog.getByText('De producten van anna@voorbeeld.nl worden gearchiveerd en alle sessies stoppen.'));
  await user.type(dialog.getByLabelText('Jouw wachtwoord'), 'correct horse battery{Enter}');
  await screen.findByText('anna@voorbeeld.nl is verwijderd. Wie binnen 30 dagen weer inlogt, kan het account herstellen.');
  assert.deepEqual(actions(), [['u2/delete', { password: 'correct horse battery' }]]);
});
test('a 503 mail.off on Gebruikers shows the server’s words', async () => {
  const { user, item, control, requests } = await usersPage();
  const lists = () => requests.filter(r => r.path === '/api/admin/accounts').length, loaded = lists();
  control.mail = false;
  await user.click(item('anna@voorbeeld.nl', 'Resetlink sturen'));
  assert.equal((await screen.findByRole('alert')).textContent, 'De server stuurt nog geen e-mail.');
  assert.equal(screen.queryByText(/Resetlink gestuurd/), null);
  assert.equal(lists(), loaded, 'the page wasn’t behind');
});
test('a sign-up code or link refused because email went off offers Account maken again, which then signs in at once', async () => {
  window.history.replaceState(null, '', '/account-maken?zoek=PS5%20Slim');
  const f = fixture(); f.control.requireSignIn = true; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await user.type(await screen.findByLabelText('E-mail'), 'ann@example.com');
  await user.type(screen.getByLabelText('Wachtwoord'), 'long enough pw{Enter}');
  await screen.findByRole('heading', { name: 'Check je mail' });
  // The server switched email off after the code went out.
  f.control.mail = false;
  await user.type(screen.getByLabelText('Code'), '123456');
  assert.equal((await screen.findByRole('alert')).textContent, 'De server stuurt nog geen e-mail.');
  assert.equal(screen.queryByLabelText('Code'), null, 'the code can do nothing more');
  await user.click(screen.getByRole('button', { name: 'Account opnieuw maken' }));
  assert.equal((await screen.findByLabelText('E-mail') as HTMLInputElement).value, 'ann@example.com');
  await user.type(screen.getByLabelText('Wachtwoord'), 'long enough pw{Enter}');
  await waitFor(() => assert.deepEqual(f.requests.find(r => r.path === '/api/track')?.body, { prompt: 'PS5 Slim' }), 'the product from the sign-up is tracked');
  assert.equal(window.location.pathname, '/');
  cleanup();
  // The link from the sign-up email: trying again won't help, a new sign-up will.
  const g = fixture(); g.control.requireSignIn = true; g.control.mail = false;
  window.history.replaceState(null, '', '/account-bevestigen#t=' + g.control.signupToken);
  render(<App api={g.api} pollInterval={25} />);
  await screen.findByRole('heading', { level: 1, name: 'Deze link werkt nu niet' });
  assert.ok(screen.getByText('De server stuurt nog geen e-mail.'));
  assert.equal(screen.queryByRole('button', { name: 'Opnieuw proberen' }), null);
  assert.equal(screen.getByRole('link', { name: 'Account maken' }).getAttribute('href'), '/account-maken');
});
test('a server that doesn’t say whether email is on counts as on', async () => {
  window.history.replaceState(null, '', '/inloggen');
  const f = fixture(); f.control.requireSignIn = true; f.control.mail = false;
  const older: API = async <T,>(path: string, method?: string, body?: unknown) => {
    const answer = await f.api<T>(path, method, body);
    if (path === '/api/session') delete (answer as { mail?: boolean }).mail;
    return answer;
  };
  render(<App api={older} pollInterval={25} />);
  await screen.findByRole('heading', { name: 'Welkom terug' });
  assert.equal(screen.getByRole('link', { name: 'Vergeten?' }).getAttribute('href'), '/wachtwoord-vergeten');
});

// The Koopregels (#76): the editor's fourth tab for admins, the spend cap sheet and the card on Profiel.
async function openBuyRules(user: ReturnType<typeof userEvent.setup>) {
  await user.click(screen.getByRole('button', { name: 'PS5 bewerken' }));
  await user.click(screen.getByRole('tab', { name: 'Koopregels' }));
  await screen.findByRole('radio', { name: /^Uit/ });
}
const buySave = () => document.getElementById('buy-save') as HTMLButtonElement;
const mainNav = () => within(screen.getByRole('navigation', { name: 'Hoofdmenu' }));
test('a normal account has no Koopregels and never asks for them', async () => {
  const f = fixture(); f.control.role = 'user'; const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await user.click(await screen.findByRole('button', { name: 'Producten', exact: true }));
  await user.click(await screen.findByRole('button', { name: 'PS5 bewerken' }));
  assert.deepEqual(screen.getAllByRole('tab').map(tab => tab.textContent), ['Zoeken', 'Volgen', 'Meldingen']);
  await user.click(mainNav().getByRole('button', { name: 'Profiel', exact: true }));
  await screen.findByRole('heading', { level: 3, name: 'E-mailadres' });
  assert.equal(screen.queryByRole('heading', { name: 'Koopregels' }), null);
  assert.equal(f.requests.some(r => r.path.includes('buy')), false, 'the admin routes are never called');
});
test('Koopregels load when their tab opens, and Automatisch says what it needs before anything is sent', async () => {
  const { user, requests } = await setup();
  await user.click(screen.getByRole('button', { name: 'PS5 bewerken' }));
  assert.equal(requests.some(r => r.path.includes('buy')), false, 'nothing loads before the tab opens');
  await user.click(screen.getByRole('tab', { name: 'Koopregels' }));
  const off = await screen.findByRole('radio', { name: /^Uit/ }) as HTMLInputElement;
  assert.equal(off.checked, true);
  assert.ok(requests.some(r => r.path === '/api/watches/default/buy-rules' && r.method === 'GET'));
  assert.ok(requests.some(r => r.path === '/api/account/buyer'));
  assert.ok(screen.getByText('De AI-koper doet hier nog niets mee.'));
  const max = screen.getByLabelText('Hoogstens betalen (€)') as HTMLInputElement;
  assert.equal(max.closest('fieldset')!.disabled, true, 'off, the limits rest');
  assert.equal(document.getElementById('save')!.closest('.save-bar')!.hasAttribute('hidden'), true, 'the product’s save bar hides on this tab');
  await user.click(screen.getByRole('radio', { name: /^Automatisch/ }));
  assert.equal(max.getAttribute('aria-invalid'), 'true', 'what Automatisch needs shows at once');
  assert.ok(screen.getByText('Automatisch kan alleen met een hoogste prijs.'));
  await user.click(buySave());
  assert.equal(document.activeElement, max);
  assert.equal(requests.filter(r => r.method === 'PUT').length, 0, 'the browser refuses it, nothing is sent');
  await user.type(max, '300');
  assert.ok(screen.getByText('Automatisch kan alleen met ophalen of verzenden aan.'));
  await user.click(screen.getByRole('switch', { name: 'Ophalen' }));
  assert.ok(screen.getByText(/geen postcode/), 'pickup without a postcode: the AI asks');
  await user.click(buySave());
  await screen.findByText('Koopregels opgeslagen.');
  const put = requests.find(r => r.method === 'PUT')!;
  assert.equal(put.path, '/api/watches/default/buy-rules');
  const defaults = buyDefaults();
  assert.deepEqual(put.body, { revision: 1, rules: { ...defaults, mode: 'auto', price: { ...defaults.price, max_cents: 30000 }, pickup: { allowed: true, max_km: 25 } } });
  assert.equal(buySave().disabled, true, 'saved, nothing to save');
});
test('a Koopregels draft is unsaved on its own: leaving asks, the product saves apart, and Enter saves only the rules', async () => {
  const { user, requests } = await setup();
  await openBuyRules(user);
  await user.click(screen.getByRole('radio', { name: /^Alles vragen/ }));
  assert.equal((document.getElementById('toggle-monitor') as HTMLButtonElement).disabled, false, 'a rules draft leaves Starten alone');
  assert.equal((document.getElementById('check-now') as HTMLButtonElement).disabled, false);
  // The product's change and save leave the rules draft as it is.
  await user.click(screen.getByRole('tab', { name: 'Zoeken' }));
  fireEvent.change(screen.getByLabelText('Product of zoekterm'), { target: { value: 'PS5 Pro' } });
  await user.click(document.getElementById('save')!);
  await screen.findByText('Productinstellingen opgeslagen en toegepast.');
  await user.click(screen.getByRole('tab', { name: 'Koopregels' }));
  assert.equal((screen.getByRole('radio', { name: /^Alles vragen/ }) as HTMLInputElement).checked, true);
  await user.click(mainNav().getByRole('button', { name: 'Dashboard', exact: true }));
  await screen.findByRole('dialog', { name: 'Wijzigingen weggooien?' });
  await user.click(screen.getByRole('button', { name: 'Verder bewerken' }));
  const productPuts = requests.filter(r => r.method === 'PUT' && r.path === '/api/watches/default').length;
  await user.type(screen.getByLabelText('Hoogstens betalen (€)'), '250{Enter}');
  await screen.findByText('Koopregels opgeslagen.');
  assert.equal(requests.filter(r => r.method === 'PUT' && r.path === '/api/watches/default').length, productPuts, 'Enter in a rule saves no product');
  assert.equal(requests.filter(r => r.method === 'PUT' && r.path === '/api/watches/default/buy-rules').at(-1)!.body.rules.price.max_cents, 25000);
  await user.click(mainNav().getByRole('button', { name: 'Dashboard', exact: true }));
  assert.equal(screen.queryByRole('dialog', { name: 'Wijzigingen weggooien?' }), null, 'saved, leaving asks nothing');
});
test('euro amounts read into cents, and an unreadable one is never “no limit”', async () => {
  const { euroToCents, centsToEuro, rulesFrom, rulesDraft, BuyFieldError } = await import('../src/buyRulesForm');
  assert.equal(euroToCents(''), null); assert.equal(euroToCents('  '), null);
  assert.equal(euroToCents('12'), 1200); assert.equal(euroToCents('12,50'), 1250); assert.equal(euroToCents('12.5'), 1250); assert.equal(euroToCents('€ 7'), 700);
  for (const bad of ['1.250', '12,555', 'abc', '-5', '1 250', '12,', '€', ' € ']) assert.equal(euroToCents(bad), undefined, bad);
  assert.equal(centsToEuro(1250, 'nl'), '12,50'); assert.equal(centsToEuro(1250, 'en'), '12.50'); assert.equal(centsToEuro(30000, 'nl'), '300'); assert.equal(centsToEuro(null, 'nl'), '');
  const on = (field: string) => (failure: unknown) => failure instanceof BuyFieldError && failure.field === field;
  const draft = rulesDraft(buyDefaults(), 'nl');
  draft.max = '1.250';
  assert.throws(() => rulesFrom(draft, false, 'nl'), on('buy-max'));
  draft.max = ''; draft.rules.shipping.allowed = true; draft.shippingCost = '0'; draft.rules.bid_listings.allowed = true; draft.bidMax = '';
  const rules = rulesFrom(draft, false, 'nl');
  assert.equal(rules.price.max_cents, null, 'empty is no limit'); assert.equal(rules.shipping.max_cost_cents, 0, 'free shipping is fine'); assert.equal(rules.bid_listings.max_cents, null, 'empty is the max');
  draft.max = '300'; draft.bidMax = '301';
  assert.throws(() => rulesFrom(draft, false, 'nl'), on('buy-bid-max'));
  draft.bidMax = ''; draft.step = '0,50';
  assert.throws(() => rulesFrom(draft, false, 'nl'), on('buy-step'));
  draft.step = '5'; draft.rules.tone = 'kort\nen vriendelijk';
  assert.throws(() => rulesFrom(draft, false, 'nl'), on('buy-tone'));
  draft.rules.tone = ' kort '; draft.rules.pay_without_yes = true;
  assert.throws(() => rulesFrom(draft, false, 'nl'), on('buy-pay'));
  assert.equal(rulesFrom(draft, true, 'nl').tone, 'kort');
});
test('paying without a yes needs shipping and a spend cap, which a sheet over the rules sets', async () => {
  const { user, requests, buy } = await setup();
  await openBuyRules(user);
  await user.click(screen.getByRole('radio', { name: /^Automatisch/ }));
  await user.type(screen.getByLabelText('Hoogstens betalen (€)'), '300');
  const pay = screen.getByRole('switch', { name: 'Betalen zonder ja' }) as HTMLInputElement;
  assert.equal(pay.disabled, true); assert.ok(screen.getByText('Kan alleen met verzenden.'));
  await user.click(screen.getByRole('switch', { name: 'Verzenden' }));
  assert.equal(pay.disabled, true); assert.ok(screen.getByText('Kan pas met een bestedingslimiet.'));
  await user.click(screen.getByRole('button', { name: 'Limiet instellen' }));
  const sheet = within(await screen.findByRole('dialog', { name: 'Bestedingslimiet' }));
  await user.type(sheet.getByLabelText('Per dag (€)'), '300');
  await user.type(sheet.getByLabelText('Per week (€)'), '200');
  await user.click(sheet.getByRole('button', { name: 'Opslaan' }));
  assert.ok(sheet.getByText(/per week niet lager dan per dag/));
  await waitFor(() => assert.equal(document.activeElement, sheet.getByLabelText('Per week (€)')));
  await user.clear(sheet.getByLabelText('Per dag (€)'));
  await user.click(sheet.getByRole('button', { name: 'Opslaan' }));
  await waitFor(() => assert.equal(screen.queryByRole('dialog', { name: 'Bestedingslimiet' }), null));
  assert.deepEqual(requests.find(r => r.path === '/api/account/buyer' && r.method === 'PUT')!.body, { revision: 0, settings: { ...buyerDefaults(), spend_cap_week_cents: 20000 } });
  assert.equal((screen.getByLabelText('Hoogstens betalen (€)') as HTMLInputElement).value, '300', 'the rules draft stays');
  assert.ok(screen.getByText('Limiet € 200 per week'));
  assert.equal(pay.disabled, false);
  await user.click(pay);
  // Shipping off turns paying off too.
  await user.click(screen.getByRole('switch', { name: 'Verzenden' }));
  assert.equal(pay.checked, false);
  await user.click(screen.getByRole('switch', { name: 'Verzenden' }));
  await user.click(pay);
  // A scam percentage starts at a value; away from it, none is sent.
  await user.selectOptions(screen.getByLabelText('Nooit zelf bij oplichting vanaf'), 'percent');
  assert.equal((screen.getByLabelText('Vanaf (%)') as HTMLInputElement).value, '50');
  await user.selectOptions(screen.getByLabelText('Nooit zelf bij oplichting vanaf'), 'likely');
  await user.click(buySave());
  await screen.findByText('Koopregels opgeslagen.');
  const rules = buy.rules.get('default')!.rules;
  assert.equal(rules.pay_without_yes, true); assert.equal(rules.shipping.allowed, true);
  assert.deepEqual(rules.scam, { stop_from: 'likely', stop_percent: null });
  // Paying without a yes is for Automatisch only.
  await user.click(screen.getByRole('radio', { name: /^Alles vragen/ }));
  assert.equal(pay.checked, false); assert.ok(screen.getByText('Alleen bij Automatisch.'));
});
test('the server’s refusals land on their field, a conflict keeps the draft, and a gone product saves nothing', async () => {
  const { user, buy } = await setup();
  await openBuyRules(user);
  await user.click(screen.getByRole('radio', { name: /^Alles vragen/ }));
  buy.refuse = new APIError('Bieden gaat in stappen van € 1 tot € 1000.', 400, { code: 'buy.step' });
  await user.click(buySave());
  const step = screen.getByLabelText('Opbieden per (€)');
  await waitFor(() => assert.equal(document.activeElement, step));
  assert.equal(step.getAttribute('aria-invalid'), 'true');
  assert.match(step.getAttribute('aria-describedby')!, /buy-step-error/);
  // Saved somewhere else meanwhile: the draft stays, Opnieuw laden takes what's saved.
  buy.rules.set('default', { rules: { ...buyDefaults(), tone: 'formeel' }, revision: 5 });
  await user.type(screen.getByLabelText('Hoe hij schrijft'), 'kort');
  await user.click(buySave());
  await screen.findByText('Deze koopregels zijn net ergens anders opgeslagen. Bekijk ze opnieuw.');
  assert.equal((screen.getByLabelText('Hoe hij schrijft') as HTMLInputElement).value, 'kort', 'the draft stays');
  await user.click(document.getElementById('buy-reload')!);
  await screen.findByText('Opgeslagen koopregels geladen.');
  assert.equal((screen.getByLabelText('Hoe hij schrijft') as HTMLInputElement).value, 'formeel');
  assert.equal((screen.getByRole('radio', { name: /^Uit/ }) as HTMLInputElement).checked, true);
  // Archived in another tab.
  buy.gone = true;
  await user.click(screen.getByRole('radio', { name: /^Alles vragen/ }));
  await user.click(buySave());
  await screen.findByText('Dit product bestaat niet (meer).');
  assert.equal(buySave().disabled, true);
});
test('an admin who loses the role loses the Koopregels tab, and its draft with it', async () => {
  const { user, control } = await setup();
  await openBuyRules(user);
  await user.click(screen.getByRole('radio', { name: /^Alles vragen/ }));
  control.role = 'user';
  await user.click(buySave());
  // Cheap checks: a role query on every DOM change of the 25 ms polling starves the timers.
  await waitFor(() => assert.equal(document.getElementById('tab-buy'), null));
  assert.equal(screen.getByRole('tab', { name: 'Zoeken' }).getAttribute('aria-selected'), 'true');
  await waitFor(() => assert.equal(document.activeElement?.id, 'tab-search'));
  await user.click(mainNav().getByRole('button', { name: 'Dashboard', exact: true }));
  assert.equal(screen.queryByRole('dialog', { name: 'Wijzigingen weggooien?' }), null, 'nothing is unsaved any more');
});
test('Koopregels hold the phone number and address the AI never names without a yes (#151)', async () => {
  const f = fixture(); const user = userEvent.setup();
  f.buy.account = { settings: buyerDefaults(), revision: 1 };
  render(<App api={f.api} pollInterval={25} />);
  await user.click(await screen.findByRole('button', { name: 'Profiel', exact: true }));
  const card = within((await screen.findByRole('heading', { level: 3, name: 'Koopregels' })).closest('section')!);
  await card.findByText(/Voornaam, ophaaltijden/);
  assert.equal(card.queryByText('Telefoon en adres bewaakt'), null, 'nothing guarded yet');
  await user.click(card.getByRole('button', { name: 'Wijzigen' }));
  const own = card.getByRole('group', { name: 'Nooit noemen zonder jouw ja' });
  assert.match(own.getAttribute('aria-describedby') ?? '', /buyer-own-help/);
  await user.type(within(own).getByLabelText('Telefoonnummer'), '06 1234');
  await user.type(within(own).getByLabelText('Straat en huisnummer'), ' Dam   12 ');
  await user.type(within(own).getByLabelText('Postcode'), '1012js');
  await user.click(card.getByRole('button', { name: 'Opslaan' }));
  assert.ok(card.getByText('Vul een Nederlands telefoonnummer in, zoals 06 12345678.'));
  await waitFor(() => assert.equal(document.activeElement, within(own).getByLabelText('Telefoonnummer')));
  assert.equal(within(own).getByLabelText('Telefoonnummer').getAttribute('aria-invalid'), 'true');
  await user.type(within(own).getByLabelText('Telefoonnummer'), '5678');
  await user.click(card.getByRole('button', { name: 'Opslaan' }));
  await card.findByText('Koopregels van je account opgeslagen.');
  const body = f.requests.find(r => r.path === '/api/account/buyer' && r.method === 'PUT')!.body as { settings: Record<string, unknown> };
  assert.deepEqual([body.settings.phone, body.settings.street, body.settings.postcode], ['06 12345678', 'Dam 12', '1012 JS']);
  assert.ok(card.getByText('Telefoon en adres bewaakt'));
  assert.equal(card.queryByText(/12345678|Dam 12/), null, 'the closed card never shows them');
});
test('Profiel holds the account’s Koopregels: first name, pickup times and the spend cap', async () => {
  const f = fixture(); const user = userEvent.setup();
  const times = Array.from({ length: 20 }, () => ({ day: 'tue' as const, from: '18:00', to: '21:00' }));
  f.buy.account = { settings: { ...buyerDefaults(), pickup_times: times }, revision: 3 };
  render(<App api={f.api} pollInterval={25} />);
  await user.click(await screen.findByRole('button', { name: 'Profiel', exact: true }));
  const card = within((await screen.findByRole('heading', { level: 3, name: 'Koopregels' })).closest('section')!);
  await card.findByText('20 ophaaltijden');
  await user.click(card.getByRole('button', { name: 'Wijzigen' }));
  await user.type(card.getByLabelText('Voornaam'), 'Sanne');
  await user.click(card.getByRole('button', { name: 'Tijd toevoegen' }));
  assert.equal((card.getByRole('button', { name: 'Tijd toevoegen' }) as HTMLButtonElement).disabled, true, 'at most 21');
  const to = document.getElementById('buyer-time-20-to') as HTMLInputElement;
  fireEvent.change(to, { target: { value: '09:00' } });
  await user.click(card.getByRole('button', { name: 'Opslaan' }));
  assert.ok(card.getByText('Een ophaaltijd begint voor hij eindigt, op dezelfde dag.'));
  await waitFor(() => assert.equal(document.activeElement, to));
  // A half-filled card is unsaved: leaving asks first.
  await user.click(mainNav().getByRole('button', { name: 'Dashboard', exact: true }));
  await user.click(await screen.findByRole('button', { name: 'Verder bewerken' }));
  await user.click(card.getByRole('button', { name: 'Zaterdag 10:00–09:00 weghalen' }));
  await user.type(card.getByLabelText('Hoogstens zonder ja per dag (€)'), '400');
  await user.type(card.getByLabelText('Per week (€)'), '100');
  await user.click(card.getByRole('button', { name: 'Opslaan' }));
  assert.ok(card.getByText(/per week niet lager dan per dag/));
  await user.clear(card.getByLabelText('Per week (€)'));
  await user.type(card.getByLabelText('Per week (€)'), '1000');
  await user.click(card.getByRole('button', { name: 'Opslaan' }));
  await card.findByText('Koopregels van je account opgeslagen.');
  assert.deepEqual(f.requests.find(r => r.path === '/api/account/buyer' && r.method === 'PUT')!.body,
    { revision: 3, settings: { version: 1, first_name: 'Sanne', pickup_times: times, spend_cap_day_cents: 40000, spend_cap_week_cents: 100000, phone: '', street: '', postcode: '' } });
  assert.ok(card.getByText(/^Sanne · 20 ophaaltijden · € 400 per dag · € 1\.000 per week$/));
  // The cap stays while a product pays without a yes; the server names it.
  f.buy.rules.set('default', { rules: { ...buyDefaults(), mode: 'auto', pay_without_yes: true }, revision: 2 });
  await user.click(card.getByRole('button', { name: 'Wijzigen' }));
  await user.clear(card.getByLabelText('Hoogstens zonder ja per dag (€)'));
  await user.clear(card.getByLabelText('Per week (€)'));
  await user.click(card.getByRole('button', { name: 'Opslaan' }));
  await card.findByText('Deze producten betalen zonder ja, dus de bestedingslimiet blijft nodig: PS5.');
  assert.equal(card.getByLabelText('Per week (€)').getAttribute('aria-invalid'), 'true');
  // Saved somewhere else meanwhile: what was typed stays, and what was left alone takes the other save.
  f.buy.account = { settings: { ...f.buy.account.settings, first_name: 'Sam' }, revision: 9 };
  await user.type(card.getByLabelText('Per week (€)'), '500');
  await user.click(card.getByRole('button', { name: 'Opslaan' }));
  await card.findByText('Deze koopregels zijn net ergens anders opgeslagen. Bekijk ze opnieuw.');
  assert.equal((card.getByLabelText('Per week (€)') as HTMLInputElement).value, '500');
  await waitFor(() => assert.equal((card.getByLabelText('Voornaam') as HTMLInputElement).value, 'Sam'));
  await user.click(card.getByRole('button', { name: 'Opslaan' }));
  await card.findByText('Koopregels van je account opgeslagen.');
  assert.deepEqual(f.buy.account.settings.first_name, 'Sam', 'the other save stays');
  assert.equal(f.buy.account.settings.spend_cap_week_cents, 50000);
});
test('the Koopregels in English', async () => {
  window.history.replaceState(null, '', '/en/');
  const f = fixture(); const user = userEvent.setup();
  render(<App api={f.api} pollInterval={25} />);
  await user.click(await screen.findByRole('button', { name: 'Products', exact: true }));
  await user.click(await screen.findByRole('button', { name: 'Edit PS5' }));
  await user.click(screen.getByRole('tab', { name: 'Buying rules' }));
  await screen.findByRole('radio', { name: /^Ask me everything/ });
  assert.ok(screen.getByRole('radio', { name: /^Automatic/ }));
  assert.ok(screen.getByText('Within these limits, without asking.'));
  assert.ok(screen.getByRole('switch', { name: 'Pay without a yes' }));
  assert.ok(screen.getByLabelText('Never act alone from scam level'));
  assert.ok(screen.getByText('The AI buyer does nothing with these yet.'));
});
// An app whose answers a test can take over one at a time: on returns an answer, or nothing for the fixture's.
async function buySetup() {
  const f = fixture(); const user = userEvent.setup();
  const hooks: { on?: (path: string, method: string, body: unknown) => Promise<unknown> | undefined } = {};
  const api: API = async <T,>(path: string, method = 'GET', body?: unknown) => {
    const answer = hooks.on?.(path, method, body);
    if (answer) { f.requests.push({ path, method, body: structuredClone(body) }); return answer as Promise<T>; }
    return f.api<T>(path, method, body);
  };
  render(<App api={api} pollInterval={25} />);
  await user.click(await screen.findByRole('button', { name: 'Producten', exact: true }));
  await screen.findByRole('button', { name: 'PS5 bewerken' });
  return { ...f, user, hooks };
}
const refusal = (text: string, status: number, code?: string) => Promise.reject(new APIError(text, status, code ? { code } : {}));
test('switching the language keeps an open Koopregels draft and loads nothing again', async () => {
  const f = fixture(), user = userEvent.setup();
  const api: API = async <T,>(path: string, method = 'GET', body?: unknown) => {
    if (path === '/api/account/language') { f.requests.push({ path, method, body }); return { required: false, authenticated: true, account: { email: 'ik@voorbeeld.nl', role: 'admin', language: 'en' } } as T; }
    return f.api<T>(path, method, body);
  };
  render(<App api={api} pollInterval={100000} visit={null} />);
  await user.click(await screen.findByRole('button', { name: 'Producten', exact: true }));
  await openBuyRules(user);
  await user.click(screen.getByRole('radio', { name: /^Alles vragen/ }));
  await user.type(screen.getByLabelText('Hoogstens betalen (€)'), '250');
  const loads = () => f.requests.filter(r => r.path === '/api/watches/default/buy-rules' && r.method === 'GET').length;
  assert.equal(loads(), 1);
  await user.click(screen.getByRole('button', { name: /^Menu, / }));
  await user.click(within(within(document.getElementById('app-menu')!).getByRole('navigation', { name: 'Taal' })).getByRole('link', { name: 'EN' }));
  await waitFor(() => assert.equal(window.location.pathname, '/en/'));
  await screen.findByRole('radio', { name: /^Ask me everything/ });
  assert.equal((screen.getByRole('radio', { name: /^Ask me everything/ }) as HTMLInputElement).checked, true, 'the draft stays');
  assert.equal((screen.getByLabelText('Pay at most (€)') as HTMLInputElement).value, '250');
  assert.equal(loads(), 1, 'nothing loads again');
  assert.equal(buySave().disabled, false, 'still unsaved');
});
test('a failed Opnieuw laden says so and leaves the form', async () => {
  const { user, hooks } = await buySetup();
  await openBuyRules(user);
  await user.click(screen.getByRole('radio', { name: /^Alles vragen/ }));
  hooks.on = (path, method) => path.endsWith('/buy-rules') && method === 'GET' ? refusal('De server reageert niet.', 503) : undefined;
  await user.click(document.getElementById('buy-reload')!);
  await screen.findByText('De server reageert niet.');
  assert.equal((screen.getByRole('radio', { name: /^Alles vragen/ }) as HTMLInputElement).checked, true, 'the form and its draft stay');
  assert.notEqual(document.getElementById('buy-save-state')!.textContent, 'Opgeslagen koopregels geladen.');
  hooks.on = undefined;
  await user.click(document.getElementById('buy-reload')!);
  await screen.findByText('Opgeslagen koopregels geladen.');
  assert.equal(screen.queryByText('De server reageert niet.'), null);
});
test('a web.admin_only refusal while the role stays says the server’s words, in the tab, the sheet and the card', async () => {
  const { user, hooks, requests, buy } = await buySetup();
  const sessions = () => requests.filter(r => r.path === '/api/session').length;
  const adminOnly = () => refusal('Alleen een beheerder ziet dit.', 403, 'web.admin_only');
  hooks.on = (path, method) => path.endsWith('/buy-rules') && method === 'GET' ? adminOnly() : undefined;
  let before = sessions();
  await user.click(screen.getByRole('button', { name: 'PS5 bewerken' }));
  await user.click(screen.getByRole('tab', { name: 'Koopregels' }));
  await screen.findByText('Alleen een beheerder ziet dit.');
  await waitFor(() => assert.ok(sessions() > before, 'the session looks again'));
  assert.ok(document.getElementById('tab-buy'), 'still an admin: the tab stays');
  hooks.on = undefined;
  await user.click(screen.getByRole('button', { name: 'Opnieuw proberen' }));
  await screen.findByRole('radio', { name: /^Uit/ });
  // Saving.
  await user.click(screen.getByRole('radio', { name: /^Alles vragen/ }));
  buy.refuse = new APIError('Alleen een beheerder ziet dit.', 403, { code: 'web.admin_only' });
  before = sessions();
  await user.click(buySave());
  await screen.findByText('Alleen een beheerder ziet dit.');
  await waitFor(() => assert.ok(sessions() > before));
  // The sheet.
  await user.click(screen.getByRole('radio', { name: /^Automatisch/ }));
  await user.type(screen.getByLabelText('Hoogstens betalen (€)'), '300');
  await user.click(screen.getByRole('switch', { name: 'Verzenden' }));
  await user.click(screen.getByRole('button', { name: 'Limiet instellen' }));
  const sheet = within(await screen.findByRole('dialog', { name: 'Bestedingslimiet' }));
  await user.type(sheet.getByLabelText('Per week (€)'), '200');
  hooks.on = (path, method) => path === '/api/account/buyer' && method === 'PUT' ? adminOnly() : undefined;
  before = sessions();
  await user.click(sheet.getByRole('button', { name: 'Opslaan' }));
  await sheet.findByText('Alleen een beheerder ziet dit.');
  await waitFor(() => assert.ok(sessions() > before));
  hooks.on = undefined;
  await user.click(sheet.getByRole('button', { name: 'Annuleren' }));
  await user.click(mainNav().getByRole('button', { name: 'Dashboard', exact: true }));
  await user.click(await screen.findByRole('button', { name: 'Wijzigingen weggooien' }));
  // The card on Profiel.
  hooks.on = (path, method) => path === '/api/account/buyer' && method === 'GET' ? adminOnly() : undefined;
  await user.click(mainNav().getByRole('button', { name: 'Profiel', exact: true }));
  const card = within((await screen.findByRole('heading', { level: 3, name: 'Koopregels' })).closest('section')!);
  await card.findByText('Alleen een beheerder ziet dit.');
});
test('the spend cap sheet: a conflict keeps what was typed, and a cap in use is named', async () => {
  const { user, buy, requests } = await buySetup();
  await openBuyRules(user);
  await user.click(screen.getByRole('radio', { name: /^Automatisch/ }));
  await user.type(screen.getByLabelText('Hoogstens betalen (€)'), '300');
  await user.click(screen.getByRole('switch', { name: 'Verzenden' }));
  await user.click(screen.getByRole('button', { name: 'Limiet instellen' }));
  let sheet = within(await screen.findByRole('dialog', { name: 'Bestedingslimiet' }));
  // Saved somewhere else meanwhile, with other caps.
  buy.account = { settings: { ...buyerDefaults(), first_name: 'Sanne', spend_cap_day_cents: 5000 }, revision: 4 };
  await user.type(sheet.getByLabelText('Per week (€)'), '200');
  await user.click(sheet.getByRole('button', { name: 'Opslaan' }));
  await sheet.findByText('Deze koopregels zijn net ergens anders opgeslagen. Bekijk ze opnieuw.');
  assert.equal((sheet.getByLabelText('Per week (€)') as HTMLInputElement).value, '200', 'what was typed stays');
  assert.equal((sheet.getByLabelText('Per dag (€)') as HTMLInputElement).value, '50', 'a field left alone takes what’s saved now');
  await user.click(sheet.getByRole('button', { name: 'Opslaan' }));
  await waitFor(() => assert.equal(screen.queryByRole('dialog', { name: 'Bestedingslimiet' }), null));
  assert.deepEqual(requests.filter(r => r.path === '/api/account/buyer' && r.method === 'PUT').at(-1)!.body,
    { revision: 4, settings: { ...buyerDefaults(), first_name: 'Sanne', spend_cap_day_cents: 5000, spend_cap_week_cents: 20000 } }, 'the other save stays');
  await user.click(screen.getByRole('switch', { name: 'Betalen zonder ja' }));
  await user.click(buySave());
  await screen.findByText('Koopregels opgeslagen.');
  // Clearing the cap while this product pays without a yes.
  await user.click(screen.getByRole('button', { name: 'Bestedingslimiet wijzigen' }));
  sheet = within(await screen.findByRole('dialog', { name: 'Bestedingslimiet' }));
  await user.clear(sheet.getByLabelText('Per dag (€)'));
  await user.clear(sheet.getByLabelText('Per week (€)'));
  await user.click(sheet.getByRole('button', { name: 'Opslaan' }));
  await sheet.findByText('Deze producten betalen zonder ja, dus de bestedingslimiet blijft nodig: PS5.');
  assert.equal(sheet.getByLabelText('Per week (€)').getAttribute('aria-invalid'), 'true');
});
test('off, a limit that doesn’t read saves as it was saved', async () => {
  const { user, requests } = await buySetup();
  await openBuyRules(user);
  await user.click(screen.getByRole('radio', { name: /^Alles vragen/ }));
  await user.type(screen.getByLabelText('Hoogstens betalen (€)'), 'abc');
  await user.type(screen.getByLabelText('Hoe hij schrijft'), 'kort');
  await user.click(screen.getByRole('radio', { name: /^Uit/ }));
  await user.click(buySave());
  await screen.findByText('Koopregels opgeslagen.');
  const rules = requests.filter(r => r.method === 'PUT' && r.path.endsWith('/buy-rules')).at(-1)!.body.rules;
  assert.equal(rules.mode, 'off'); assert.equal(rules.price.max_cents, null, 'the saved max'); assert.equal(rules.tone, 'kort', 'what reads is kept');
});
test('an answer that comes after the Koopregels went changes nothing', async () => {
  const { user, hooks, api } = await buySetup();
  let release = () => {};
  hooks.on = (path, method, body) => path.endsWith('/buy-rules') && method === 'PUT'
    ? new Promise(resolve => { release = () => resolve(api(path, method, body)); }) : undefined;
  await openBuyRules(user);
  await user.click(screen.getByRole('radio', { name: /^Alles vragen/ }));
  await user.click(buySave());
  hooks.on = undefined;
  await user.click(mainNav().getByRole('button', { name: 'Dashboard', exact: true }));
  await user.click(await screen.findByRole('button', { name: 'Wijzigingen weggooien' }));
  await user.click(mainNav().getByRole('button', { name: 'Producten', exact: true }));
  await openBuyRules(user);
  await user.click(screen.getByRole('radio', { name: /^Automatisch/ }));
  await act(async () => { release(); await new Promise(resolve => setTimeout(resolve, 50)); });
  await user.click(mainNav().getByRole('button', { name: 'Dashboard', exact: true }));
  await screen.findByRole('dialog', { name: 'Wijzigingen weggooien?' });
});
test('the Koopregels refuse what the server refuses: format characters, and a hidden bid max above a lowered max goes', async () => {
  const { hasControl, rulesFrom, rulesDraft, restingDraft } = await import('../src/buyRulesForm');
  for (const bad of ['a­b', 'a​b', 'a‎b', 'a b', 'a b', 'a\tb', '﻿']) assert.equal(hasControl(bad), true, JSON.stringify(bad));
  for (const good of ['kort en vriendelijk', 'éèñ', '👨‍👩‍👧', 'می‌خواهم']) assert.equal(hasControl(good), false, good);
  const draft = rulesDraft({ ...buyDefaults(), bid_listings: { allowed: false, max_cents: 40000 } }, 'nl');
  draft.max = '300';
  assert.equal(rulesFrom(draft, false, 'nl').bid_listings.max_cents, null, 'hidden and above the max: gone');
  draft.max = '500';
  assert.equal(rulesFrom(draft, false, 'nl').bid_listings.max_cents, 40000, 'below it, kept');
  const saved = rulesDraft(buyDefaults(), 'nl');
  const off = rulesDraft(buyDefaults(), 'nl');
  off.max = 'abc'; off.step = '0'; off.rules.tone = 'a\nb';
  off.rules.scam = { stop_from: 'percent', stop_percent: null }; off.scamPercent = '0';
  const rested = restingDraft(off, saved, false, 'nl');
  assert.deepEqual(rested.rules.scam, saved.rules.scam, 'Percentage with a bad number: the saved scam stop comes back');
  assert.equal(rested.max, saved.max); assert.equal(rested.step, saved.step); assert.equal(rested.rules.tone, saved.rules.tone);
  assert.doesNotThrow(() => rulesFrom(rested, false, 'nl'));
});
test('the Profiel card: an empty Van is the error, and a failed load can be tried again', async () => {
  const { user, hooks } = await buySetup();
  hooks.on = (path, method) => path === '/api/account/buyer' && method === 'GET' ? refusal('De server reageert niet.', 503) : undefined;
  await user.click(mainNav().getByRole('button', { name: 'Profiel', exact: true }));
  const card = within((await screen.findByRole('heading', { level: 3, name: 'Koopregels' })).closest('section')!);
  await card.findByText('De server reageert niet.');
  hooks.on = undefined;
  await user.click(card.getByRole('button', { name: 'Opnieuw proberen' }));
  await user.click(await card.findByRole('button', { name: 'Wijzigen' }));
  await user.click(card.getByRole('button', { name: 'Tijd toevoegen' }));
  const from = document.getElementById('buyer-time-0-from') as HTMLInputElement;
  fireEvent.change(from, { target: { value: '' } });
  await user.click(card.getByRole('button', { name: 'Opslaan' }));
  await waitFor(() => assert.equal(document.activeElement, from));
  assert.equal(from.getAttribute('aria-invalid'), 'true');
  assert.equal(document.getElementById('buyer-time-0-to')!.hasAttribute('aria-invalid'), false);
});

test('the Marktplaats session shows its state, never the session, and disconnects after a yes', async () => {
  const { MarktplaatsSession, sessionBadge } = await import('../src/MarktplaatsSession');
  const { messages } = await import('../src/i18n');
  type Answer = import('../src/MarktplaatsSession').SessionAnswer;
  const user = userEvent.setup({document});
  const calls: { path: string; method?: string }[] = [];
  const api: API = async <T,>(path: string, method?: string) => { calls.push({ path, method }); return { live: false, connected: false, session: null } as T; };
  const now = new Date().toISOString();
  let answer: Answer = { live: true, connected: true, session: { status: 'needs_login', detail: 'logged_out', connected_at: now, status_at: now, used_at: now } };
  const change = (next: Answer) => { answer = next; };
  const { rerender } = render(<MarktplaatsSession api={api} answer={answer} change={change} />);
  assert.ok(screen.getByText('Opnieuw inloggen', { selector: '.badge' }));
  assert.ok(screen.getByText(/Je bent uitgelogd op Marktplaats/));
  assert.deepEqual(sessionBadge(answer, messages.nl.session), { text: 'Opnieuw inloggen', tone: 'blocked' });
  assert.deepEqual(sessionBadge({ live: true, connected: false, session: null }, messages.nl.session), null);
  // The first press only asks.
  await user.click(screen.getByRole('button', { name: 'Sessie ontkoppelen' }));
  assert.equal(calls.length, 0);
  const dialog = screen.getByRole('dialog', { hidden: true });
  await user.click(within(dialog).getByRole('button', { name: 'Sessie ontkoppelen', hidden: true }));
  await screen.findByText('Sessie ontkoppeld. Log ook uit op marktplaats.nl.');
  assert.deepEqual(calls, [{ path: '/api/account/marktplaats-session', method: 'DELETE' }]);
  rerender(<MarktplaatsSession api={api} answer={answer} change={change} />);
  assert.ok(screen.getByText(/Nog geen sessie gekoppeld/));
  assert.ok(screen.getByText(/Uitgeschakeld: de app gebruikt geen Marktplaats-sessie/));
});

test('the Marktplaats session card says when it could not load, retries, and loads again on return', async () => {
  const { MarktplaatsSession, useMarktplaatsSession } = await import('../src/MarktplaatsSession');
  type Answer = import('../src/MarktplaatsSession').SessionAnswer;
  const user = userEvent.setup({document});
  let calls = 0;
  let down = true;
  const now = new Date().toISOString();
  const api: API = async <T,>() => {
    calls++;
    if (down) throw new Error('offline');
    return { live: true, connected: true, session: { status: calls > 2 ? 'blocked' : 'ok', detail: '', connected_at: now, status_at: now, used_at: null } } as T;
  };
  function Card() {
    const [answer, change, failed, retry] = useMarktplaatsSession(api, true);
    return <MarktplaatsSession api={api} answer={answer} change={(next: Answer) => change(next)} failed={failed} retry={retry} />;
  }
  render(<Card />);
  await screen.findByText('Kon de sessie niet laden.');
  assert.equal(screen.queryByText('Sessie laden…'), null);
  down = false;
  await user.click(screen.getByRole('button', { name: 'Opnieuw proberen' }));
  await screen.findByText('Werkt', { selector: '.badge' });
  assert.equal(screen.queryByText('Kon de sessie niet laden.'), null);
  window.dispatchEvent(new window.Event('focus'));
  await screen.findByText('Geblokkeerd', { selector: '.badge' });
  assert.equal(calls, 3);
});

// The AI buyer's negotiations (#80): a small server of its own.
function negotiationServer() {
  const now = Date.now(), hour = 3600000;
  const question = { id: 'q1', negotiation_id: 'n1', kind: 'price', spends_money: true, note: 'Verkoper vraagt €280', created_ms: now - hour, expires_ms: now + 3 * hour, status: 'open',
    step: { send: [{ kind: 'bid', amount_cents: 27000 }] } };
  const base = { product_id: 'w1', product: 'ps5', item_id: 'm1', url: 'https://www.marktplaats.nl/v/m1', usual_cents: 28000, price_type: 'FIXED', paused: false, dry_run: false, created_ms: now - 5 * hour, updated_ms: now - hour, finished_ms: null };
  const n1: Record<string, unknown> = { ...base, id: 'n1', title: 'PS5 Slim disc, 2 controllers', asking_cents: 30000, state: 'waiting_for_you', driver: 'ai', agreed_cents: null, question,
    last_event: { seq: 7, id: 'e7', at_ms: now - hour, kind: 'message_in', actor: 'seller', body: 'Voor €280 is hij van jou.' } };
  const n2 = { ...base, id: 'n2', title: 'Nintendo Switch OLED wit', asking_cents: 26000, state: 'contacted', driver: 'ai', agreed_cents: null, question: null,
    last_event: { seq: 3, id: 'e3', at_ms: now - 2 * hour, kind: 'bid_out', actor: 'ai', amount_cents: 21500 } };
  const done = { ...base, id: 'n3', title: 'Sony WH-1000XM5', asking_cents: 26000, usual_cents: 24000, state: 'done', driver: 'user', agreed_cents: 18500, question: null, finished_ms: now - 24 * hour, last_event: null };
  const events = [
    { seq: 1, id: 'e1', at_ms: now - 5 * hour, kind: 'state', actor: 'app', state_to: 'found' },
    { seq: 3, id: 'e3', at_ms: now - 4 * hour, kind: 'message_out', actor: 'ai', body: 'Hoi Jan, is de PS5 nog te koop?' },
    { seq: 4, id: 'e4', at_ms: now - 3 * hour, kind: 'reason', actor: 'ai', reason: 'Start under the asking price.' },
    { seq: 5, id: 'e5', at_ms: now - 3 * hour, kind: 'bid_out', actor: 'ai', amount_cents: 25000 },
    { seq: 7, id: 'e7', at_ms: now - hour, kind: 'message_in', actor: 'seller', body: 'Voor €280 is hij van jou.' },
  ];
  const actions: Record<string, unknown>[] = [{ id: 'a1', kind: 'message', text: 'Kan ik zaterdag ophalen?', made_by: 'ai', status: 'dry_run', created_ms: now - hour }];
  const calls: { path: string; method: string; body?: unknown }[] = [];
  const control = { answer: '' as '' | 'answered' };
  const api: API = async <T,>(path: string, method = 'GET', body?: unknown) => {
    calls.push({ path, method, body });
    if (path === '/api/negotiations?view=waiting') return { items: n1.state === 'waiting_for_you' ? [n1] : [], next: '' } as T;
    if (path === '/api/negotiations?view=open') return { items: [n1, n2], next: '' } as T;
    if (path === '/api/negotiations?view=finished') return { items: [done], next: '' } as T;
    if (path === '/api/negotiations/n1') return { ...n1, rules: { price: { max_cents: 29000 } }, events, actions } as T;
    if (path === '/api/approvals/q1/answer') {
      if (control.answer === 'answered') throw new APIError('Deze vraag is al beantwoord.', 409, { code: 'buyer.approval_answered' });
      Object.assign(n1, { state: 'negotiating', question: null }); return {} as T;
    }
    if (path === '/api/negotiations/n1/take-over') { Object.assign(n1, { driver: 'user', state: 'negotiating', question: null }); return n1 as T; }
    if (path === '/api/negotiations/n1/bids') { const b = body as { amount_cents: number }; actions.push({ id: 'a2', kind: 'bid', amount_cents: b.amount_cents, made_by: 'user', status: 'pending', created_ms: Date.now() }); return n1 as T; }
    if (path === '/api/negotiations/n1/state') { const b = body as { state: string; agreed_cents: number }; Object.assign(n1, { state: b.state, agreed_cents: b.agreed_cents }); return n1 as T; }
    throw new APIError('Niet gevonden', 404);
  };
  return { api, calls, control, n1 };
}

test('negotiations: the list, the conversation and Ja, as in Telegram', async () => {
  const { NegotiationsPage } = await import('../src/Negotiations');
  const server = negotiationServer(); const user = userEvent.setup();
  function Page() { const [id, setID] = useState<string | null>(null); return <NegotiationsPage api={server.api} online selected={id} select={setID} changed={() => {}} />; }
  render(<Page />);
  const row = await screen.findByRole('button', { name: /PS5 Slim disc/ });
  assert.match(row.textContent ?? '', /Wacht op jou/);
  assert.match(screen.getByRole('button', { name: /Nintendo Switch/ }).textContent ?? '', /Wacht op verkoper.*AI bood €\s?215/);
  await user.click(row);
  const card = await screen.findByRole('region', { name: 'Wacht op jou' });
  assert.match(card.textContent ?? '', /Vraagprijs €\s?300 · jouw max €\s?290/);
  assert.match(card.textContent ?? '', /Verkoper: “Voor €280 is hij van jou.”/);
  assert.match(card.textContent ?? '', /Ja = bieden: €\s?270/);
  const chat = screen.getByRole('list', { name: 'PS5 Slim disc, 2 controllers' });
  assert.match(chat.textContent ?? '', /Hoi Jan, is de PS5 nog te koop\?/);
  assert.match(chat.textContent ?? '', /AI · Start under the asking price\./, 'the AI’s reason, as it gave it');
  assert.match(chat.textContent ?? '', /proefrit · niet verstuurd/, 'a dry run says so');
  await user.click(within(card).getByRole('button', { name: 'Ja' }));
  await screen.findByText(/Ja: bieden: €\s?270/);
  assert.deepEqual(server.calls.find(c => c.path === '/api/approvals/q1/answer')?.body, { answer: 'yes' });
});

test('negotiations: a question answered elsewhere says so, and Zelf antwoorden sends an instruction', async () => {
  const { WaitingCard } = await import('../src/Negotiations');
  const server = negotiationServer(); const user = userEvent.setup();
  const waiting = await server.api<{ items: Negotiation[] }>('/api/negotiations?view=waiting');
  render(<WaitingCard api={server.api} waiting={waiting.items} reload={() => {}} openAll={() => {}} open={() => {}} />);
  const card = screen.getByRole('region', { name: 'Wacht op jou' });
  await user.click(within(card).getByRole('button', { name: 'Zelf antwoorden' }));
  await user.type(within(card).getByRole('textbox', { name: 'Zeg tegen de AI' }), 'Bied €260');
  server.control.answer = 'answered';
  await user.click(within(card).getByRole('button', { name: 'Versturen' }));
  await screen.findByText('Deze vraag is al beantwoord, misschien in Telegram.');
  assert.deepEqual(server.calls.find(c => c.path === '/api/approvals/q1/answer')?.body, { answer: 'instruct', text: 'Bied €260' });
});

test('negotiations: taking over, a bid of your own, and what was agreed', async () => {
  const { NegotiationsPage } = await import('../src/Negotiations');
  const server = negotiationServer(); const user = userEvent.setup();
  render(<NegotiationsPage api={server.api} online selected="n1" select={() => {}} changed={() => {}} />);
  await user.click(await screen.findByRole('button', { name: 'Overnemen' }));
  await screen.findByText('Jij stuurt', { selector: '.neg-drive-who' });
  await user.click(screen.getByRole('radio', { name: 'Bod' }));
  await user.type(screen.getByRole('textbox', { name: 'Bedrag in euro' }), '265');
  await user.click(screen.getByRole('button', { name: 'Stuur' }));
  const bid = await waitFor(() => { const call = server.calls.find(c => c.path === '/api/negotiations/n1/bids'); assert.ok(call); return call.body as { amount_cents: number; key: string }; });
  assert.equal(bid.amount_cents, 26500);
  assert.match(bid.key, /^[0-9a-f-]{36}$/);
  await screen.findByText(/klaar om te sturen/);
  await user.click(screen.getByLabelText('Meer acties'));
  await user.click(screen.getByRole('button', { name: 'Afgesproken voor…' }));
  await user.type(screen.getByRole('textbox', { name: 'Afgesproken prijs in euro' }), '265');
  await user.click(screen.getByRole('button', { name: 'Opslaan' }));
  await waitFor(() => assert.deepEqual(server.calls.find(c => c.path === '/api/negotiations/n1/state')?.body, { state: 'agreed', agreed_cents: 26500 }));
});

test('negotiations: Afgerond shows what was paid next to the usual price', async () => {
  const { NegotiationsPage } = await import('../src/Negotiations');
  const server = negotiationServer(); const user = userEvent.setup();
  render(<NegotiationsPage api={server.api} online selected={null} select={() => {}} changed={() => {}} />);
  await user.click(await screen.findByRole('tab', { name: 'Afgerond' }));
  const row = await screen.findByRole('button', { name: /Sony WH-1000XM5/ });
  assert.match(row.textContent ?? '', /€\s?185 betaald · gewoon €\s?240/);
  assert.match(row.textContent ?? '', /23% onder de gewone prijs/);
});

test('negotiations: amounts are read as people type them in euros', async () => {
  const { parseEuro } = await import('../src/Negotiations');
  const cases: [string, number | null][] = [['265', 26500], ['265,50', 26550], ['1.250', 125000], ['1.250,50', 125050], ['€ 1250', 125000], ['265.5', 26550], ['0', null], ['12,345', null], ['1.25.0', null], ['abc', null], ['', null]];
  for (const [text, cents] of cases) assert.equal(parseEuro(text), cents, text);
});

test('negotiations: a send edited after a failure gets a new key', async () => {
  const { NegotiationsPage } = await import('../src/Negotiations');
  const server = negotiationServer(); const user = userEvent.setup();
  Object.assign(server.n1, { driver: 'user', state: 'negotiating', question: null });
  const keys: string[] = [];
  let fail = true;
  const api: API = async <T,>(path: string, method = 'GET', body?: unknown) => {
    if (path === '/api/negotiations/n1/messages') { keys.push((body as { key: string }).key); if (fail) { fail = false; throw new APIError('Even niet bereikbaar.', 503); } return server.n1 as T; }
    return server.api<T>(path, method, body);
  };
  render(<NegotiationsPage api={api} online selected="n1" select={() => {}} changed={() => {}} />);
  const field = await screen.findByRole('textbox', { name: 'Typ je bericht' });
  await user.type(field, 'Doe €265?');
  await user.click(screen.getByRole('button', { name: 'Stuur' }));
  await screen.findByText('Even niet bereikbaar.');
  await user.type(field, ' Vanavond?');
  await user.click(screen.getByRole('button', { name: 'Stuur' }));
  await waitFor(() => assert.equal(keys.length, 2));
  assert.notEqual(keys[0], keys[1], 'other words, another key');
});

// The final review of #80, one test per point or a few together.
const late = <T,>() => { let done!: (v: T) => void; const promise = new Promise<T>(resolve => { done = resolve; }); return { promise, done }; };

test('negotiations: a question past its time is not asked, on the card or in the conversation', async () => {
  const { WaitingCard, AskCard } = await import('../src/Negotiations');
  const server = negotiationServer();
  const now = Date.now();
  const old = { ...server.n1, id: 'n0', title: 'Oude vraag', question: { ...(server.n1.question as object), id: 'q0', expires_ms: now - 1000 } } as unknown as Negotiation;
  const fresh = { ...server.n1, id: 'n9', title: 'Nieuwe vraag', question: { ...(server.n1.question as object), id: 'q9' } } as unknown as Negotiation;
  const { unmount } = render(<WaitingCard api={server.api} waiting={[old, fresh]} reload={() => {}} openAll={() => {}} open={() => {}} />);
  const card = screen.getByRole('region', { name: 'Wacht op jou' });
  assert.match(card.textContent ?? '', /Nieuwe vraag/, 'an expired question doesn’t hide the one that still asks');
  assert.equal(screen.queryByText(/andere vraag wacht/), null);
  unmount();
  render(<AskCard api={server.api} n={old} question={old.question!} done={() => {}} />);
  screen.getByText('Deze vraag is verlopen.');
  assert.equal(screen.queryByRole('button', { name: 'Ja' }), null);
});

test('negotiations: signing out forgets the waiting questions, also a reply that comes late', async () => {
  const { useWaiting } = await import('../src/Negotiations');
  const server = negotiationServer();
  const slow = late<unknown>();
  let hold = false;
  const api: API = async <T,>(path: string, method = 'GET', body?: unknown) => hold ? slow.promise as Promise<T> : server.api<T>(path, method, body);
  function Count({ on }: { on: boolean }) { return <p>{useWaiting(api, on).items.length} wachten</p>; }
  const { rerender } = render(<Count on />);
  await screen.findByText('1 wachten');
  hold = true;
  rerender(<Count on={false} />);
  screen.getByText('0 wachten');
  rerender(<Count on />);
  rerender(<Count on={false} />);
  await act(async () => { slow.done({ items: [server.n1], next: '' }); await slow.promise; });
  screen.getByText('0 wachten');
});

test('negotiations: Pauzeer goes by the question, and an old one says what happened', async () => {
  const { WaitingCard } = await import('../src/Negotiations');
  const server = negotiationServer(); const user = userEvent.setup();
  const paths: string[] = [];
  const api: API = async <T,>(path: string, method = 'GET', body?: unknown) => {
    paths.push(path);
    if (path === '/api/approvals/q1/pause') throw new APIError('Al beantwoord.', 409, { code: 'buyer.approval_answered' });
    return server.api<T>(path, method, body);
  };
  render(<WaitingCard api={api} waiting={[server.n1 as unknown as Negotiation]} reload={() => {}} openAll={() => {}} open={() => {}} />);
  await user.click(screen.getByRole('button', { name: 'Pauzeer' }));
  await screen.findByText('Deze vraag is al beantwoord, misschien in Telegram.');
  assert.ok(paths.includes('/api/approvals/q1/pause'));
  assert.ok(!paths.some(p => p.endsWith('/n1/pause')), 'not the negotiation whatever the question');
});

test('negotiations: Zelf antwoorden keeps its text when the server fails, and Stuur zelf says where it goes', async () => {
  const { WaitingCard } = await import('../src/Negotiations');
  const server = negotiationServer(); const user = userEvent.setup();
  let fail = true;
  const api: API = async <T,>(path: string, method = 'GET', body?: unknown) => {
    if (path === '/api/approvals/q1/answer' && fail) { fail = false; throw new APIError('Even niet bereikbaar.', 503); }
    return server.api<T>(path, method, body);
  };
  render(<WaitingCard api={api} waiting={[server.n1 as unknown as Negotiation]} reload={() => {}} openAll={() => {}} open={() => {}} />);
  await user.click(screen.getByRole('button', { name: 'Zelf antwoorden' }));
  await user.click(screen.getByRole('radio', { name: 'Stuur zelf' }));
  await user.type(screen.getByRole('textbox', { name: 'Stuur zelf' }), 'Zaterdag ophalen?');
  await user.click(screen.getByRole('button', { name: 'Versturen' }));
  await screen.findByText('Even niet bereikbaar.');
  assert.equal((screen.getByRole('textbox', { name: 'Stuur zelf' }) as HTMLTextAreaElement).value, 'Zaterdag ophalen?');
  await user.click(screen.getByRole('button', { name: 'Versturen' }));
  await screen.findByText('Je bericht staat klaar voor de verkoper.');
});

test('negotiations: the composer holds still while sending, and a Proefrit says nothing goes out', async () => {
  const { NegotiationsPage, parseEuro } = await import('../src/Negotiations');
  const server = negotiationServer(); const user = userEvent.setup();
  Object.assign(server.n1, { driver: 'user', state: 'negotiating', question: null, dry_run: true });
  const slow = late<unknown>();
  const api: API = async <T,>(path: string, method = 'GET', body?: unknown) => path === '/api/negotiations/n1/messages' ? slow.promise as Promise<T> : server.api<T>(path, method, body);
  render(<NegotiationsPage api={api} online selected="n1" select={() => {}} changed={() => {}} />);
  const field = await screen.findByRole('textbox', { name: 'Typ je bericht' }) as HTMLInputElement;
  screen.getByText(/Proefrit: het blijft hier en gaat niet naar de verkoper\./);
  await user.type(field, 'Doe €265?');
  await user.click(screen.getByRole('button', { name: 'Stuur' }));
  assert.equal(field.readOnly, true, 'no typing while it is sent');
  assert.equal((screen.getByRole('radio', { name: 'Bod' }) as HTMLButtonElement).disabled, true);
  await act(async () => { slow.done(server.n1); await slow.promise; });
  await waitFor(() => assert.equal(field.value, ''));
  assert.equal(field.readOnly, false);
  for (const [text, cents] of [['1.2,50', null], ['12.34,5', null], ['1.250,5', 125050], ['2,5', 250]] as const) assert.equal(parseEuro(text), cents, text);
});

test('negotiations: on a phone the conversation starts at its end with focus on its title, and back goes to the row', async () => {
  const { NegotiationsPage } = await import('../src/Negotiations');
  const server = negotiationServer(); const user = userEvent.setup();
  const media = window.matchMedia, scroll = window.HTMLElement.prototype.scrollIntoView;
  let scrolled = 0;
  window.matchMedia = ((query: string) => ({ matches: true, media: query, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {} })) as unknown as typeof window.matchMedia;
  window.HTMLElement.prototype.scrollIntoView = function () { scrolled++; };
  try {
    function Page() { const [id, setID] = useState<string | null>(null); return <NegotiationsPage api={server.api} online selected={id} select={setID} changed={() => {}} />; }
    render(<Page />);
    await user.click(await screen.findByRole('button', { name: /PS5 Slim disc/ }));
    const title = await screen.findByRole('heading', { level: 3, name: 'PS5 Slim disc, 2 controllers' });
    await waitFor(() => assert.equal(document.activeElement, title));
    assert.equal(scrolled, 1);
    await user.click(screen.getByRole('button', { name: /Onderhandelingen/ }));
    await waitFor(() => assert.equal(document.activeElement, screen.getByRole('button', { name: /PS5 Slim disc/ })));
  } finally { window.matchMedia = media; window.HTMLElement.prototype.scrollIntoView = scroll; }
});

test('negotiations: a failed load can be tried again, and a late reply doesn’t undo a newer one', async () => {
  const { NegotiationsPage } = await import('../src/Negotiations');
  const server = negotiationServer(); const user = userEvent.setup();
  let failList = true, failDetail = true, detail = 0;
  const slow = late<unknown>();
  const api: API = async <T,>(path: string, method = 'GET', body?: unknown) => {
    if (path === '/api/negotiations?view=open' && failList) { failList = false; throw new APIError('Stuk.', 503); }
    if (path === '/api/negotiations/n1') {
      if (failDetail) { failDetail = false; throw new APIError('Stuk.', 503); }
      if (++detail === 2) return slow.promise as Promise<T>;
      return server.api<T>(path, method, body).then(d => ({ ...d as object, title: detail === 1 ? 'PS5 eerst' : 'PS5 nieuw' }) as T);
    }
    return server.api<T>(path, method, body);
  };
  render(<NegotiationsPage api={api} online selected="n1" select={() => {}} changed={() => {}} />);
  const retries = await screen.findAllByRole('button', { name: 'Opnieuw proberen' });
  assert.equal(retries.length, 2, 'the list and the conversation');
  for (const retry of retries) await user.click(retry);
  await screen.findByRole('button', { name: /Nintendo Switch/ });
  await screen.findByRole('heading', { level: 3, name: 'PS5 eerst' });
  act(() => { document.dispatchEvent(new window.Event("visibilitychange")); });
  act(() => { document.dispatchEvent(new window.Event("visibilitychange")); });
  await screen.findByRole('heading', { level: 3, name: 'PS5 nieuw' });
  await act(async () => { slow.done(await server.api('/api/negotiations/n1').then(d => ({ ...d as object, title: 'PS5 oud' }))); await slow.promise; });
  screen.getByRole('heading', { level: 3, name: 'PS5 nieuw' });
});

test('negotiations: the thread goes by time, a corrected price shows, and idle says how long', async () => {
  const { NegotiationsPage, StateWord } = await import('../src/Negotiations');
  const server = negotiationServer();
  const now = Date.now(), hour = 3600000;
  const api: API = async <T,>(path: string, method = 'GET', body?: unknown) => {
    const answer = await server.api<T>(path, method, body);
    if (path !== '/api/negotiations/n1') return answer;
    const d = answer as unknown as { events: unknown[]; actions: unknown[] };
    return { ...d, question: null,
      events: [...d.events, { seq: 8, id: 'e8', at_ms: now - hour / 2, kind: 'state', actor: 'user', state_from: 'agreed', state_to: 'agreed', amount_cents: 24000, reason: 'price_changed' }],
      actions: [{ id: 'a0', kind: 'message', text: 'Eerder klaargezet', made_by: 'user', status: 'failed', created_ms: now - 3.5 * hour }, ...d.actions] } as T;
  };
  render(<NegotiationsPage api={api} online selected="n1" select={() => {}} changed={() => {}} />);
  const chat = await screen.findByRole('list', { name: 'PS5 Slim disc, 2 controllers' });
  const text = chat.textContent ?? '';
  assert.ok(text.indexOf('Eerder klaargezet') < text.indexOf('Start under the asking price'), 'an older action before newer events');
  assert.match(text, /Prijs aangepast: €\s?240/);
  cleanup();
  const base = server.n1 as unknown as Negotiation;
  render(<>
    <StateWord n={{ ...base, state: 'stopped', last_event: { seq: 9, id: 'e9', at_ms: now, kind: 'state', actor: 'app', state_to: 'stopped', reason: 'idle_long' } } as Negotiation} />
    <StateWord n={{ ...base, state: 'agreed', driver: 'user', agreed_cents: 25000, last_event: { seq: 9, id: 'e9', at_ms: now, kind: 'idle', actor: 'app' } } as Negotiation} />
  </>);
  screen.getByText('Gestopt · 180 dagen niets gebeurd');
  screen.getByText('Afgesproken · 30 dagen niets gebeurd');
});

test('negotiations: Niet gelukt asks first, and a double Opslaan records once', async () => {
  const { NegotiationsPage } = await import('../src/Negotiations');
  const server = negotiationServer(); const user = userEvent.setup();
  Object.assign(server.n1, { driver: 'user', state: 'negotiating', question: null });
  const states: unknown[] = [];
  const slow = late<unknown>();
  const api: API = async <T,>(path: string, method = 'GET', body?: unknown) => {
    if (path === '/api/negotiations/n1/state') { states.push(body); return (states.length === 1 ? slow.promise : server.api(path, method, body)) as Promise<T>; }
    return server.api<T>(path, method, body);
  };
  render(<NegotiationsPage api={api} online selected="n1" select={() => {}} changed={() => {}} />);
  await user.click(await screen.findByLabelText('Meer acties'));
  await user.click(screen.getByRole('button', { name: 'Afgesproken voor…' }));
  await user.type(screen.getByRole('textbox', { name: 'Afgesproken prijs in euro' }), '250');
  const save = screen.getByRole('button', { name: 'Opslaan' });
  fireEvent.click(save); fireEvent.click(save);
  await act(async () => { slow.done(server.n1); await slow.promise; });
  assert.equal(states.length, 1, 'one price, not two');
  await user.click(screen.getByLabelText('Meer acties'));
  await user.click(screen.getByRole('button', { name: 'Niet gelukt' }));
  const ask = screen.getByRole('alertdialog', { name: 'Niet gelukt' });
  assert.equal(states.length, 1, 'nothing yet');
  await user.click(within(ask).getByRole('button', { name: 'Ja, niet gelukt' }));
  await waitFor(() => assert.deepEqual(states[1], { state: 'lost', agreed_cents: 0 }));
});

test('negotiations: the agreed price form is a row of the header, which wraps it under the title at 390 px', async () => {
  const { NegotiationsPage } = await import('../src/Negotiations');
  const server = negotiationServer(); const user = userEvent.setup();
  Object.assign(server.n1, { driver: 'user', state: 'negotiating', question: null });
  render(<NegotiationsPage api={server.api} online selected="n1" select={() => {}} changed={() => {}} />);
  await user.click(await screen.findByLabelText('Meer acties'));
  await user.click(screen.getByRole('button', { name: 'Afgesproken voor…' }));
  const form = screen.getByRole('textbox', { name: 'Afgesproken prijs in euro' }).closest('form')!;
  // style.css: .neg-head wraps, and .neg-head .neg-price takes the full width.
  assert.equal(form.className, 'neg-price');
  assert.ok(form.parentElement!.classList.contains('neg-head'));
});

// The pickup on the dashboard (#144).
function pickupServer(atMs: number, more: Record<string, unknown> = {}) {
  const server = negotiationServer();
  Object.assign(server.n1, { state: 'pickup_planned', question: null, agreed_cents: 26500, pickup: { at_ms: atMs, place: 'Dorpsstraat 12 & 14, Utrecht', seller_name: 'Jan' }, ...more });
  const calls: { path: string; body?: unknown }[] = [];
  let refuse = '';
  const api: API = async <T,>(path: string, method = 'GET', body?: unknown) => {
    if (path.startsWith('/api/negotiations/n1/pickup/')) {
      calls.push({ path, body });
      if (refuse) throw new APIError('Anders.', 409, { code: refuse });
      const pickup = server.n1.pickup as Record<string, unknown>;
      Object.assign(server.n1, { state: path.endsWith('/done') ? 'done' : 'pickup_planned', pickup: path.endsWith('/cant') ? null : path.endsWith('/failed') ? { ...pickup, failed: true } : pickup, paused: path.endsWith('/failed') });
      return server.n1 as T;
    }
    if (path === '/api/negotiations?view=pickups') return { items: [server.n1], next: '' } as T;
    return server.api<T>(path, method, body);
  };
  return { ...server, api, calls, refuse: (code = 'buyer.no_pickup') => { refuse = code; } };
}
// The hour on a day from today in Amsterdam, where pickups are, whatever the
// test machine's zone.
const atDay = (days: number, hour: number) => {
  const [y, m, d] = new Intl.DateTimeFormat('en-CA', { timeZone: 'Europe/Amsterdam' }).format(Date.now()).split('-').map(Number);
  const guess = Date.UTC(y, m - 1, d + days, hour);
  const wall = (ms: number) => { const p = Object.fromEntries(new Intl.DateTimeFormat('en-US', { timeZone: 'Europe/Amsterdam', hourCycle: 'h23', year: 'numeric', month: 'numeric', day: 'numeric', hour: 'numeric', minute: 'numeric' }).formatToParts(ms).map(x => [x.type, Number(x.value)])); return Date.UTC(p.year, p.month - 1, p.day, p.hour, p.minute); };
  return guess - (wall(guess) - guess);
};

test('pickup: the conversation shows when, where and with whom, and Lukt niet asks first', async () => {
  const { NegotiationsPage } = await import('../src/Negotiations');
  const at = atDay(1, 14);
  const server = pickupServer(at); const user = userEvent.setup();
  render(<NegotiationsPage api={server.api} online selected="n1" select={() => {}} changed={() => {}} />);
  const card = await screen.findByRole('region', { name: 'Ophalen' });
  assert.match(card.textContent ?? '', /morgen · 14:00/);
  assert.match(card.textContent ?? '', /bij Jan/);
  assert.match(card.textContent ?? '', /Afgesproken · €\s?265/);
  const link = within(card).getByRole('link', { name: /Dorpsstraat 12 & 14, Utrecht/ });
  assert.equal(link.getAttribute('href'), 'https://www.google.com/maps/search/?api=1&query=Dorpsstraat%2012%20%26%2014%2C%20Utrecht');
  assert.equal(link.getAttribute('target'), '_blank');
  assert.equal(within(card).queryByRole('button', { name: 'Gelukt' }), null, 'not before the time');
  await user.click(within(card).getByRole('button', { name: 'Lukt niet' }));
  const ask = within(card).getByRole('alertdialog', { name: 'Lukt niet' });
  assert.match(ask.textContent ?? '', /Lukt morgen 14:00 niet\? .* vraagt Jan om een andere tijd/);
  assert.equal(server.calls.length, 0, 'nothing yet');
  await user.click(within(ask).getByRole('button', { name: 'Ja, lukt niet' }));
  await screen.findByText('De AI plant een nieuwe afspraak met de verkoper.');
  assert.deepEqual(server.calls, [{ path: '/api/negotiations/n1/pickup/cant', body: { at_ms: at, place: 'Dorpsstraat 12 & 14, Utrecht' } }]);
  await waitFor(() => assert.equal(screen.queryByRole('region', { name: 'Ophalen' }), null));
});

test('pickup: from its time on it asks Gelukt or Niet gelukt, and a moved pickup says so', async () => {
  const { NegotiationsPage } = await import('../src/Negotiations');
  const at = Date.now() - 3600000;
  const server = pickupServer(at); const user = userEvent.setup();
  const { unmount } = render(<NegotiationsPage api={server.api} online selected="n1" select={() => {}} changed={() => {}} />);
  let card = await screen.findByRole('region', { name: 'Opgehaald?' });
  assert.equal(within(card).queryByRole('button', { name: 'Lukt niet' }), null, 'only Gelukt or Niet gelukt after the time');
  await user.click(within(card).getByRole('button', { name: 'Niet gelukt' }));
  const ask = within(card).getByRole('alertdialog', { name: 'Niet gelukt' });
  assert.equal(document.getElementById(ask.getAttribute('aria-describedby')!)?.tagName, 'P', 'the dialog is described by its question');
  await user.click(within(card).getByRole('button', { name: 'Annuleren' }));
  assert.equal(document.activeElement, within(card).getByRole('button', { name: 'Niet gelukt' }), 'Annuleren gives the focus back');
  assert.equal(server.calls.length, 0);
  server.refuse();
  await user.click(within(card).getByRole('button', { name: 'Gelukt' }));
  await screen.findByText('De afspraak is intussen veranderd of al beantwoord. Kijk opnieuw.');
  server.refuse('buyer.pickup_time');
  await user.click(within(card).getByRole('button', { name: 'Gelukt' }));
  await screen.findByText('Dat past niet meer bij de ophaaltijd. Kijk opnieuw.');
  unmount();
  const again = pickupServer(at);
  render(<NegotiationsPage api={again.api} online selected="n1" select={() => {}} changed={() => {}} />);
  card = await screen.findByRole('region', { name: 'Opgehaald?' });
  await user.click(within(card).getByRole('button', { name: 'Niet gelukt' }));
  await user.click(within(card).getByRole('button', { name: 'Ja, niet gelukt' }));
  await screen.findByText('Gepauzeerd. Kies in het gesprek wat nu.');
  assert.deepEqual(again.calls, [{ path: '/api/negotiations/n1/pickup/failed', body: { at_ms: at, place: 'Dorpsstraat 12 & 14, Utrecht' } }]);
  await waitFor(() => assert.equal(screen.queryByRole('region', { name: 'Opgehaald?' }), null), 'answered: the card goes');
  cleanup();
  const { StateWord } = await import('../src/Negotiations');
  render(<StateWord n={again.n1 as unknown as Negotiation} />);
  assert.equal(screen.queryByText(/Opgehaald\?/), null, 'after Niet gelukt the row has no pickup');
});

test('pickup: offline the answers wait', async () => {
  const { PickupCard } = await import('../src/Negotiations');
  const server = pickupServer(Date.now() - 3600000);
  render(<PickupCard api={server.api} n={server.n1 as unknown as Negotiation} online={false} done={() => {}} />);
  const card = screen.getByRole('region', { name: 'Opgehaald?' });
  assert.ok((within(card).getByRole('button', { name: 'Gelukt' }) as HTMLButtonElement).disabled);
  assert.ok((within(card).getByRole('button', { name: 'Niet gelukt' }) as HTMLButtonElement).disabled);
});

test('pickup: Lukt niet says who plans again, and a dry run stays off the Dashboard', async () => {
  const { NegotiationsPage, PickupsCard } = await import('../src/Negotiations');
  const server = pickupServer(atDay(1, 14), { driver: 'user' }); const user = userEvent.setup();
  render(<NegotiationsPage api={server.api} online selected="n1" select={() => {}} changed={() => {}} />);
  const card = await screen.findByRole('region', { name: 'Ophalen' });
  await user.click(within(card).getByRole('button', { name: 'Lukt niet' }));
  assert.match(within(card).getByRole('alertdialog').textContent ?? '', /spreek zelf een andere tijd af met Jan/);
  await user.click(within(card).getByRole('button', { name: 'Ja, lukt niet' }));
  await screen.findByText('De afspraak vervalt. Spreek een nieuwe af in het gesprek.');
  cleanup();
  const dry = { ...(server.n1 as unknown as Negotiation), pickup: { at_ms: atDay(0, 23), place: 'x' }, state: 'pickup_planned', dry_run: true } as Negotiation;
  render(<PickupsCard api={server.api} pickups={[dry]} reload={() => {}} open={() => {}} />);
  assert.equal(screen.queryByRole('region'), null);
});

test('pickup: the Dashboard card shows from the day before, the first one first', async () => {
  const { PickupsCard } = await import('../src/Negotiations');
  const server = pickupServer(atDay(1, 14));
  const base = server.n1 as unknown as Negotiation;
  const at = (id: string, title: string, ms: number) => ({ ...base, id, title, pickup: { at_ms: ms, place: 'Markt 1, Utrecht', seller_name: 'Ans' } }) as Negotiation;
  const later = at('n7', 'Switch OLED', atDay(3, 11));
  const { rerender } = render(<PickupsCard api={server.api} pickups={[later]} reload={() => {}} open={() => {}} />);
  assert.equal(screen.queryByRole('region'), null, 'three days ahead: not yet');
  const opened: string[] = [];
  const third = at('n7', 'Switch OLED', atDay(1, 18));
  rerender(<PickupsCard api={server.api} pickups={[at('n5', 'PS5 Slim', atDay(1, 14)), third, at('n6', 'Fiets', Date.now() + 3600000)]} reload={() => {}} open={id => opened.push(id)} />);
  const card = screen.getByRole('region', { name: 'Ophalen' });
  assert.match(card.textContent ?? '', /Fiets/, 'the first pickup first');
  assert.match(card.textContent ?? '', /bij Ans · €\s?265/);
  const user = userEvent.setup();
  await user.click(screen.getByRole('button', { name: 'Naar het gesprek' }));
  const more = screen.getByRole('list', { name: 'Nog 2 afspraken om op te halen' });
  await user.click(within(more).getByRole('button', { name: 'PS5 Slim · morgen 14:00' }));
  await user.click(within(more).getByRole('button', { name: /^Switch OLED · / }));
  assert.deepEqual(opened, ['n6', 'n5', 'n7']);
});

test('pickup: the row and the thread say what happened to the pickup', async () => {
  const { NegotiationsPage, StateWord } = await import('../src/Negotiations');
  const now = Date.now(), at = atDay(2, 10);
  const server = pickupServer(at);
  const api: API = async <T,>(path: string, method = 'GET', body?: unknown) => {
    const answer = await server.api<T>(path, method, body);
    if (path !== '/api/negotiations/n1') return answer;
    const d = answer as unknown as { events: unknown[] };
    return { ...d, events: [...d.events,
      { seq: 8, id: 'p1', at_ms: now - 3000, kind: 'pickup', actor: 'ai', data: { at_ms: at } },
      { seq: 9, id: 'p2', at_ms: now - 2000, kind: 'pickup_cleared', actor: 'user' },
      { seq: 10, id: 'p3', at_ms: now - 1000, kind: 'pickup_check', actor: 'app' }] } as T;
  };
  render(<NegotiationsPage api={api} online selected="n1" select={() => {}} changed={() => {}} />);
  const chat = await screen.findByRole('list', { name: 'PS5 Slim disc, 2 controllers' });
  assert.match(chat.textContent ?? '', /Ophalen gepland · /);
  assert.match(chat.textContent ?? '', /Ophalen lukt je niet · afspraak vervallen/);
  assert.match(chat.textContent ?? '', /Gevraagd of het gelukt is/);
  cleanup();
  const n = server.n1 as unknown as Negotiation;
  render(<><StateWord n={n} /><StateWord n={{ ...n, pickup: { at_ms: now - 1000, place: 'x' } }} /><StateWord n={{ ...n, state: 'done' }} /></>);
  screen.getByText(/^Ophalen · /);
  screen.getByText(/^Opgehaald\? · vandaag/);
  assert.equal(screen.queryAllByText(/Ophalen|Opgehaald/).length, 2, 'not after the end');
});
