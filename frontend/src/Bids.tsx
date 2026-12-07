import { useEffect, useRef, useState } from 'react';
import { useT } from './i18n';
import { useFormat } from './i18n/format';
import type { MarketListing, ViewRules } from './types';

const DAY = 24 * 60 * 60 * 1000;
// How long a listing has to be on sale before it counts as a chance to bid.
export const BID_AFTER_DAYS = 14;
// The offer stays between these shares of the asking price: lower rarely
// works, higher is hardly an offer.
const LOWEST_SHARE = .7, HIGHEST_SHARE = .88;

export interface BidChance { listing: MarketListing; days: number; bid: number }

// Biedkans (.impeccable/mockups/dashboard-schets.html): listings above your
// max that we have seen on sale for weeks, where the seller may take less.
// The offer is your max, or 12% under the asking price when that is lower,
// in whole fives; a listing whose offer would be under 70% of its asking
// price is no chance. The market comes cheapest first, so these are the
// cheapest chances. All amounts are in cents.
// rules are the deal rules' Biedkans (an admin's Dealregels page), when the
// server sends them; else the defaults above.
export function bidChances(market: MarketListing[], max: number | null, rules?: ViewRules, now = Date.now(), limit = 3): BidChance[] {
  if (max === null) return [];
  const after = rules?.chance_days ?? BID_AFTER_DAYS;
  const highest = rules ? 1 - rules.chance_offer_percent / 100 : HIGHEST_SHARE, lowest = rules ? rules.chance_floor_percent / 100 : LOWEST_SHARE;
  const chances: BidChance[] = [];
  for (const listing of market) {
    const days = Math.floor((now - listing.first_seen_ms) / DAY);
    if (listing.price_cents <= max || days < after) continue;
    const bid = Math.floor(Math.min(max, listing.price_cents * highest) / 500) * 500;
    if (bid < listing.price_cents * lowest) continue;
    chances.push({ listing, days, bid });
    if (chances.length === limit) break;
  }
  return chances;
}

// The chances under the ruler, where they are dashed tags. "Bericht
// opstellen" writes a first message with the offer; you copy it and send it
// on Marktplaats yourself: nothing is sent from here.
export function BidChances({ chances, max, days = BID_AFTER_DAYS }: { chances: BidChance[]; max: number; days?: number }) {
  const t = useT().overview.bids, { euro } = useFormat();
  const [open, setOpen] = useState<BidChance | null>(null);
  const [text, setText] = useState('');
  const [copied, setCopied] = useState<'' | 'done' | 'failed'>('');
  const dialog = useRef<HTMLDialogElement>(null);
  const field = useRef<HTMLTextAreaElement>(null);
  const copyButton = useRef<HTMLButtonElement>(null);
  const opener = useRef<HTMLElement | null>(null);
  useEffect(() => {
    const sheet = dialog.current;
    if (!open || !sheet || sheet.open || typeof sheet.showModal !== 'function') return;
    sheet.showModal();
    // Copy first: most people send it as it is, and on a phone the keyboard
    // would cover the buttons.
    copyButton.current?.focus();
  }, [open]);
  const start = (chance: BidChance, button: HTMLButtonElement) => {
    opener.current = button;
    // "NIEUW!!" ends the sentence by itself; the message adds its own full stop.
    setText(t.message(chance.listing.title.trim().replace(/[\s.,;:!?]+$/, ''), chance.listing.city, euro(chance.bid)));
    setCopied('');
    setOpen(chance);
  };
  const close = () => {
    if (dialog.current?.open) dialog.current.close();
    setOpen(null);
    opener.current?.focus();
  };
  async function copy() {
    try {
      await navigator.clipboard.writeText(text);
      setCopied('done');
    } catch {
      // Without clipboard access the text is selected, to copy by hand.
      field.current?.select();
      setCopied('failed');
    }
  }
  // The dialog stays while it is open, even when its listing leaves the
  // market meanwhile (sold, reserved, or under the max): the message isn't lost.
  return <>{chances.length > 0 && <section className="overview-bids" aria-labelledby="bids-title">
    <div className="overview-section-heading"><h4 id="bids-title">{t.title}</h4><p>{t.intro(days)}</p></div>
    <ul>{chances.map(chance => <li key={chance.listing.id} className="overview-bid">
      <strong className="overview-bid-price">{euro(chance.listing.price_cents)}</strong>
      <div className="overview-bid-info">
        <h5><a href={chance.listing.url} target="_blank" rel="noopener noreferrer">{chance.listing.title}</a></h5>
        <p>{[chance.listing.city, t.days(chance.days), t.over(euro(chance.listing.price_cents - max))].filter(Boolean).join(' · ')}</p>
      </div>
      <div className="overview-bid-offer">
        <p><span className="overview-bid-amount">{t.offer(euro(chance.bid))}</span><small>{t.offerWhy(Math.round((1 - chance.bid / chance.listing.price_cents) * 100))}</small></p>
        <button type="button" className="secondary" aria-haspopup="dialog" onClick={event => start(chance, event.currentTarget)}>{t.write}</button>
      </div>
    </li>)}</ul>
  </section>}
    <dialog ref={dialog} className="add-sheet bid-sheet" aria-labelledby="bid-sheet-title"
      onCancel={event => { event.preventDefault(); close(); }} onClick={event => { if (event.target === event.currentTarget) close(); }}>
      {open && <div className="add-sheet-body">
        <div><h2 id="bid-sheet-title">{t.sheetTitle}</h2><p className="bid-sheet-note">{t.sheetNote(euro(open.bid), open.listing.title)}</p></div>
        <div className="field"><label htmlFor="bid-message">{t.messageLabel}</label>
          <textarea id="bid-message" ref={field} rows={5} maxLength={1500} value={text} onChange={event => { setText(event.target.value); setCopied(''); }} /></div>
        <p className={'bid-sheet-status' + (copied === 'failed' ? ' is-failed' : '')} role="status">{copied === 'done' ? t.copied : copied === 'failed' ? t.copyFailed : ''}</p>
        <div className="bid-sheet-actions">
          <button type="button" ref={copyButton} className="secondary" onClick={() => void copy()}>{t.copy}</button>
          <a className="button-link bid-sheet-open" href={open.listing.url} target="_blank" rel="noopener noreferrer">{t.openListing}</a>
        </div>
        <button type="button" className="link-button bid-sheet-close" onClick={close}>{t.close}</button>
      </div>}
    </dialog>
  </>;
}
