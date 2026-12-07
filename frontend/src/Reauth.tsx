import { useCallback, useEffect, useId, useRef, useState } from 'react';
import { APIError } from './api';
import { useT } from './i18n';
import type { API } from './types';

// "Eerst even: ben jij het?" (#107). Making an AI key, letting an app in,
// linking Telegram (#158) and a first password need proof from the last 10
// minutes: a sign-in, the
// password, or a code from the mail for an account without a password. A
// page shows the block in itself (no dialog) while that proof is missing; its
// action button first sends what was typed here, then does the action.

// GET /api/account/reauth.
export interface ReauthState { fresh_until: string | null; password: boolean; email: string; mail?: boolean }

const fresh = (state: ReauthState) => !!state.fresh_until && Date.parse(state.fresh_until) > Date.now() + 5000;

// The server's answer to an action that needs proof first.
export const needsReauth = (failure: unknown) => failure instanceof APIError && failure.status === 403 && failure.body.code === 'account.reauth_needed';

// Proof given in one block counts for the others on the page (the Telegram
// sheet on the account page, say): they look again.
const provedEvent = 'mm-reauth-proved';
// How long proof given here counts by this browser's own clock: the server's
// window, less a margin.
const trustFor = 10 * 60_000 - 5000;

// enabled: false loads nothing, for a block that isn't on screen yet (the
// Telegram sheet); it starts over each time it turns true.
export function useReauth(api: API, enabled = true) {
  const [state, setState] = useState<ReauthState | null>(null);
  const [secret, setSecret] = useState('');
  // The server said proof is missing: trust that over this browser's clock,
  // which may run behind, until proof is given.
  const [forced, setForced] = useState(false);
  // Just proved here: until then (this browser's clock, timed from the
  // proof) trust that over fresh_until, which a clock that runs ahead reads
  // as past already. An action's 403 ends it sooner.
  const [trustedUntil, setTrustedUntil] = useState(0);
  // The state couldn't be loaded: the action's 403 decides.
  const [failed, setFailed] = useState(false);
  const load = useCallback(() => api<ReauthState>('/api/account/reauth').then(next => { setState(next); setFailed(false); })
    .catch(() => { setFailed(true); /* the action's 403 asks again */ }), [api]);
  // Each time it turns on or off it starts over: proof may have come from
  // another page, and a sheet opened again mustn't act on the last opening's.
  // Only then: a page may hand in a new api on every render.
  const latest = useRef(load);
  latest.current = load;
  useEffect(() => {
    setState(null); setForced(false); setTrustedUntil(0); setFailed(false);
    if (enabled) void latest.current();
  }, [enabled]);
  useEffect(() => {
    if (!enabled) return;
    const again = () => { setForced(false); void latest.current(); };
    window.addEventListener(provedEvent, again);
    return () => window.removeEventListener(provedEvent, again);
  }, [enabled]);
  // Not yet known counts as fresh: the server refuses the action if not, and
  // the block shows then.
  const needed = !!state && (forced || (trustedUntil ? Date.now() > trustedUntil : !fresh(state)));
  return {
    state, needed, failed, secret, setSecret,
    // Sends the password or code typed in the block, when proof is missing.
    // A missing value throws, with field 'reauth' for the form.
    async prove(missing: string) {
      if (!state || !needed) return;
      const value = secret.trim();
      if (!value) throw new APIError(missing, 400, { field: 'reauth' });
      try {
        setState(await api<ReauthState>('/api/account/reauth', 'POST', state.password ? { password: secret } : { code: value.replace(/\s/g, '') }));
        setSecret(''); setForced(false); setTrustedUntil(Date.now() + trustFor);
        window.dispatchEvent(new window.Event(provedEvent));
      } catch (failure) {
        if (failure instanceof APIError) failure.body.field = 'reauth';
        throw failure;
      }
    },
    // After an action said proof is missing (the window ran out meanwhile).
    stale() { setForced(true); setTrustedUntil(0); void load(); },
  };
}
export type Reauth = ReturnType<typeof useReauth>;

// The block. invalid: the last error is about what was typed here.
// inputId: the field's id, so a form can focus it after an error about it.
// level: the heading's, one below the page's or card's.
export function ReauthBlock({ api, reauth, inputId, invalid = false, errorId, text, disabled = false, level = 4 }: { api: API; reauth: Reauth; inputId?: string; invalid?: boolean; errorId?: string; text?: string; disabled?: boolean; level?: 2 | 3 | 4 }) {
  const { reauth: t, common } = useT();
  const id = useId();
  const input = inputId ?? id + '-input';
  const [sending, setSending] = useState(false);
  const [sent, setSent] = useState(false);
  const [note, setNote] = useState('');
  if (!reauth.needed || !reauth.state) return null;
  const { password, email } = reauth.state;
  const Heading = `h${level}` as const;
  // No password and no email: nothing can prove it here now.
  if (!password && reauth.state.mail === false) return <div className="reauth" role="group" aria-labelledby={id + '-title'}>
    <Heading id={id + '-title'}>{t.title}</Heading>
    <p>{t.mailOff}</p>
  </div>;
  async function sendCode() {
    if (sending) return;
    setSending(true); setNote('');
    try { await api('/api/account/reauth/code', 'POST', {}); setSent(true); setNote(t.sent(email)); }
    catch (failure) { setNote(failure instanceof Error && failure.message ? failure.message : common.somethingWrong); }
    finally { setSending(false); }
  }
  return <div className="reauth" role="group" aria-labelledby={id + '-title'}>
    <Heading id={id + '-title'}>{t.title}</Heading>
    <p>{text ?? (password ? t.passwordText : t.codeText(email))}</p>
    {!password && <div className="button-group"><button type="button" className="secondary" disabled={sending || disabled} onClick={() => void sendCode()}>{sending ? t.sending : sent ? t.resend : t.send}</button></div>}
    <div role="status">{note && <p className="field-note">{note}</p>}</div>
    {/* The code field is always there: a code sent before a reload still works. */}
    <div className="field"><label htmlFor={input}>{password ? t.password : t.code}</label>
      <input id={input} type={password ? 'password' : 'text'} autoComplete={password ? 'current-password' : 'one-time-code'} inputMode={password ? undefined : 'numeric'}
        value={reauth.secret} onChange={event => reauth.setSecret(event.target.value)} disabled={disabled}
        aria-invalid={invalid || undefined} aria-describedby={invalid ? errorId : undefined} /></div>
  </div>;
}
