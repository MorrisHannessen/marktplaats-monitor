// Texts of "Eerst even: ben jij het?" (Reauth.tsx, #107): the block before an
// AI key, an app's Toestaan or a first password. Dutch first; English has the
// same shape.
const nl = {
  title: 'Eerst even: ben jij het?',
  passwordText: 'Typ je wachtwoord. Daarna hoef je dit 10 minuten niet meer.',
  codeText: (email: string) => `We sturen een code naar ${email}. Daarna hoef je dit 10 minuten niet meer.`,
  keyText: 'Een sleutel geeft een agent toegang tot je account. Typ je wachtwoord om hem te maken.',
  // The Telegram sheet (#158): a linked chat stays linked after this session.
  telegramPassword: 'Je koppelt zo een Telegram-chat aan je account. Typ eerst je wachtwoord; daarna hoef je dit 10 minuten niet meer.',
  telegramCode: (email: string) => `Je koppelt zo een Telegram-chat aan je account. We sturen eerst een code naar ${email}; daarna hoef je dit 10 minuten niet meer.`,
  go: 'Ga verder',
  going: 'Even controleren…',
  password: 'Wachtwoord',
  code: 'Code uit je mail',
  send: 'Stuur code',
  resend: 'Stuur een nieuwe code',
  sending: 'Bezig met sturen…',
  sent: (email: string) => `Code gestuurd naar ${email}. Hij werkt 10 minuten.`,
  missingPassword: 'Typ eerst je wachtwoord.',
  missingCode: 'Typ eerst de code uit je mail.',
  mailOff: 'De server stuurt nu geen e-mail, dus we kunnen je geen code sturen. Log opnieuw in zodra e-mail weer werkt, of vraag het via Contact.',
};

const en: typeof nl = {
  title: 'First: is it you?',
  passwordText: 'Type your password. After that you won’t need to for 10 minutes.',
  codeText: (email: string) => `We’ll send a code to ${email}. After that you won’t need to for 10 minutes.`,
  keyText: 'A key gives an agent access to your account. Type your password to make it.',
  telegramPassword: 'You’re about to link a Telegram chat to your account. Type your password first; after that you won’t need to for 10 minutes.',
  telegramCode: (email: string) => `You’re about to link a Telegram chat to your account. We’ll send a code to ${email} first; after that you won’t need to for 10 minutes.`,
  go: 'Continue',
  going: 'Checking…',
  password: 'Password',
  code: 'Code from your email',
  send: 'Send code',
  resend: 'Send a new code',
  sending: 'Sending…',
  sent: (email: string) => `Code sent to ${email}. It works for 10 minutes.`,
  missingPassword: 'Type your password first.',
  missingCode: 'Type the code from your email first.',
  mailOff: 'The server sends no email right now, so we can’t send you a code. Log in again once email works, or ask through Contact.',
};

export default { nl, en };
