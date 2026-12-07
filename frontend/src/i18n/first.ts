// Texts of the dashboard without products (FirstProduct.tsx): three questions,
// one at a time. Dutch first; English has the same shape, so a missing or
// extra key fails the build. Values that vary are functions. Amounts arrive
// formatted ("€ 300" / "€300").
const nl = {
  steps: (n: number) => `Stap ${n} van 3`,
  back: 'Terug',
  next: 'Verder',
  what: 'Wat zoek je?',
  // The search box: its label is the question above it, for screen readers.
  box: { label: 'Wat zoek je?', placeholder: 'Bijv. PS5 Slim', send: 'Verder', empty: 'Typ het product dat je zoekt.', examplesLabel: 'Voorbeelden' },
  price: 'Wat mag hij kosten?',
  maxLabel: 'Je maximumprijs in euro',
  maxError: 'Vul een bedrag in, zoals 300, of laat het leeg.',
  fetching: 'Prijzen ophalen…',
  failed: 'Prijzen ophalen lukte niet. Vul zelf je max in.',
  tooFew: 'Te weinig advertenties voor een gangbare prijs.',
  under: (n: number) => `${n} nu onder je max`,
  usual: (low: string, high: string) => `meestal ${low} – ${high}`,
  slider: 'Je max op de liniaal',
  where: 'Hoe ver mag het zijn?',
  postcode: 'Postcode',
  postcodeError: 'Vul je postcode in, zoals 3512 JK, of kies Heel Nederland.',
  distances: 'Afstand',
  km: (km: string) => `${km} km`,
  everywhere: 'Heel Nederland',
  start: 'Start met zoeken',
  wait: 'Even geduld…',
};

const en: typeof nl = {
  steps: n => `Step ${n} of 3`,
  back: 'Back',
  next: 'Next',
  what: 'What are you looking for?',
  box: { label: 'What are you looking for?', placeholder: 'E.g. PS5 Slim', send: 'Next', empty: 'Type the product you’re looking for.', examplesLabel: 'Examples' },
  price: 'How much can it cost?',
  maxLabel: 'Your max price in euros',
  maxError: 'Enter an amount, such as 300, or leave it empty.',
  fetching: 'Looking up prices…',
  failed: 'Looking up prices didn’t work. Enter your max yourself.',
  tooFew: 'Too few listings for a usual price.',
  under: n => `${n} under your max now`,
  usual: (low, high) => `usually ${low} – ${high}`,
  slider: 'Your max on the ruler',
  where: 'How far away can it be?',
  postcode: 'Postcode',
  postcodeError: 'Enter your postcode, such as 3512 JK, or choose Anywhere.',
  distances: 'Distance',
  km: km => `${km} km`,
  everywhere: 'Anywhere',
  start: 'Start searching',
  wait: 'One moment…',
};

export default { nl, en };
