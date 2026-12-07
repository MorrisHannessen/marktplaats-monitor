// Texts of the three "how it works" cards on the homepage (HowItWorks.tsx).
// Dutch first; English has the same shape, so a missing or extra key fails
// the build. Values that vary are functions.
const nl = {
  // The one made-up product all three cards use.
  product: 'Koptelefoon',
  // What the typed max starts with, before the digits.
  currency: '€ ',
  lookingFor: 'Wat zoek je?',
  max: 'Maximaal',
  follow: 'Volg dit product',
  onMarktplaats: 'Nu op Marktplaats',
  underMax: (n: number) => `${n} onder je max`,
  maxLine: (amount: string) => `max ${amount}`,
  searching: 'Zoekt nu',
  seen: (n: number) => `${n} bekeken`,
  why: { expensive: 'te duur', broken: 'kapot', suspicious: 'verdacht', fits: 'past', almost: 'net te duur' },
  now: 'nu',
  banner: (amount: string) => `${amount} onder je max · Utrecht`,
  title: 'Draadloze koptelefoon, z.g.a.n.',
  similar: (price: string, similar: string) => `${price} · vergelijkbaar ~${similar}`,
  normal: 'Ziet er normaal uit · 6%',
  open: 'Open op Marktplaats',
  cards: [
    ['Zeg wat je zoekt', 'Het product en het meeste dat je ervoor wilt betalen. Meer hoeven we niet te weten.'],
    ['Onze bot speurt mee', 'Elke paar minuten, ook als jij slaapt. Te duur, kapot of verdacht? Die laat hij liggen.'],
    ['Jij krijgt een seintje', 'Een Telegram-bericht met de prijs, de plaats en of de verkoper te vertrouwen is. Eén tik en je ziet de advertentie.'],
  ] as [string, string][],
};

const en: typeof nl = {
  product: 'Headphones',
  currency: '€',
  lookingFor: 'What are you looking for?',
  max: 'Max price',
  follow: 'Track this product',
  onMarktplaats: 'On Marktplaats now',
  underMax: (n: number) => `${n} under your max`,
  maxLine: (amount: string) => `max ${amount}`,
  searching: 'Searching',
  seen: (n: number) => `${n} checked`,
  why: { expensive: 'too expensive', broken: 'broken', suspicious: 'suspicious', fits: 'fits', almost: 'just too expensive' },
  now: 'now',
  banner: (amount: string) => `${amount} under your max · Utrecht`,
  title: 'Wireless headphones, like new',
  similar: (price: string, similar: string) => `${price} · similar ads ~${similar}`,
  normal: 'Looks normal · 6%',
  open: 'Open on Marktplaats',
  cards: [
    ['Say what you want', 'The product and the most you want to pay for it. That’s all we need to know.'],
    ['Our bot keeps looking', 'Every few minutes, even while you sleep. Too expensive, broken or suspicious? It skips those.'],
    ['You get a heads-up', 'A Telegram message with the price, the place and whether the seller can be trusted. One tap and you see the listing.'],
  ],
};

export default { nl, en };
