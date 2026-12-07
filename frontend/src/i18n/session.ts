// Texts of the signed-in Marktplaats session of the AI buyer
// (MarktplaatsSession.tsx, #74). Dutch first; English has the same shape.
const nl = {
  title: 'Marktplaats-sessie voor de AI-koper',
  intro: 'Met je eigen ingelogde sessie kan de AI-koper straks als jou berichten sturen en bieden. Je wachtwoord komt nooit in deze app.',
  loading: 'Sessie laden…',
  retry: 'Opnieuw proberen',
  loadError: 'Kon de sessie niet laden.',
  none: 'Nog geen sessie gekoppeld.',
  connectLater: 'Koppelen komt in een volgende versie.',
  off: 'Uitgeschakeld: de app gebruikt geen Marktplaats-sessie en stuurt niets naar Marktplaats (MARKTPLAATS_SESSION_LIVE staat uit).',
  status: {
    ok: 'Werkt',
    needs_login: 'Opnieuw inloggen',
    blocked: 'Geblokkeerd',
    challenged: 'Controle nodig',
    rate_limited: 'Afgeremd',
  },
  explain: {
    ok: 'De sessie werkt. De app houdt hem levend met af en toe één lichte vraag aan Marktplaats.',
    needs_login: 'Je bent uitgelogd op Marktplaats. Koppel opnieuw; tot dan doet de AI-koper niets op Marktplaats.',
    blocked: 'Marktplaats blokkeert je account of het adres van de server. Kijk op marktplaats.nl wat er aan de hand is.',
    challenged: 'Marktplaats wil eerst een controle in de browser. De AI-koper wacht.',
    rate_limited: 'Marktplaats remt de AI-koper af. Hij wacht even en gaat dan verder.',
  },
  connected: (when: string) => `Gekoppeld ${when}`,
  used: (when: string) => `laatst gebruikt ${when}`,
  disconnect: 'Sessie ontkoppelen',
  dialogTitle: 'Sessie ontkoppelen?',
  dialogText: 'De app vergeet je sessie meteen, en je lopende onderhandelingen stoppen. Log ook uit op marktplaats.nl, dan werkt de sessie nergens meer.',
  keep: 'Gekoppeld laten',
  disconnected: 'Sessie ontkoppeld. Log ook uit op marktplaats.nl.',
};

const en: typeof nl = {
  title: 'Marktplaats session for the AI buyer',
  intro: 'With your own signed-in session, the AI buyer will be able to send messages and bid as you. Your password never enters this app.',
  loading: 'Loading the session…',
  retry: 'Try again',
  loadError: "Couldn't load the session.",
  none: 'No session connected yet.',
  connectLater: 'Connecting comes in a next version.',
  off: 'Switched off: the app uses no Marktplaats session and sends nothing to Marktplaats (MARKTPLAATS_SESSION_LIVE is off).',
  status: {
    ok: 'Working',
    needs_login: 'Sign in again',
    blocked: 'Blocked',
    challenged: 'Check needed',
    rate_limited: 'Slowed down',
  },
  explain: {
    ok: 'The session works. The app keeps it alive with one light request to Marktplaats now and then.',
    needs_login: "You were signed out on Marktplaats. Connect again; until then the AI buyer does nothing on Marktplaats.",
    blocked: "Marktplaats is blocking your account or the server's address. Check on marktplaats.nl what's wrong.",
    challenged: 'Marktplaats wants a check in the browser first. The AI buyer waits.',
    rate_limited: 'Marktplaats is slowing the AI buyer down. It waits a while, then carries on.',
  },
  connected: (when: string) => `Connected ${when}`,
  used: (when: string) => `last used ${when}`,
  disconnect: 'Disconnect the session',
  dialogTitle: 'Disconnect the session?',
  dialogText: 'The app forgets your session at once, and your running negotiations stop. Sign out on marktplaats.nl too, so the session works nowhere.',
  keep: 'Keep it connected',
  disconnected: 'Session disconnected. Sign out on marktplaats.nl too.',
};

export default { nl, en };
