// Texts shared by many screens. Dutch first; English has the same shape, so a
// missing or extra key fails the build.
const nl = {
  somethingWrong: 'Er ging iets mis. Probeer het opnieuw.',
  loading: 'Laden…',
  language: {
    label: 'Taal',
    // Each language is named in its own language, so anyone can find theirs.
    names: { nl: 'Nederlands', en: 'English' },
    short: { nl: 'NL', en: 'EN' },
    switchTo: { nl: 'Bekijk in het Nederlands', en: 'View in English' },
  },
};

const en: typeof nl = {
  somethingWrong: 'Something went wrong. Try again.',
  loading: 'Loading…',
  language: {
    label: 'Language',
    names: { nl: 'Nederlands', en: 'English' },
    short: { nl: 'NL', en: 'EN' },
    switchTo: { nl: 'Bekijk in het Nederlands', en: 'View in English' },
  },
};

export default { nl, en };
