import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from 'react'
import { SESSION_EXPIRED_EVENT, SETUP_REQUIRED, probeAuth, resolveApiBase, signIn as apiSignIn, signOut as apiSignOut, type ApiAdmin } from '../lib/api'
import { LoginPage } from '../pages/auth/LoginPage'
import { SetupPage } from '../pages/setup/SetupPage'
import { ResetPasswordPage, resetTokenFromHash } from '../pages/auth/ResetPasswordPage'
import { PartnerPage, isPartnerHash } from '../pages/partner/PartnerPage'
import { LogoMark, MechLabel } from '../components/ui'
import { useTranslation } from 'react-i18next'

/**
 * Demo mode renders the mockup with sample data and a demonstration gate. API mode asks a
 * real server who we are and, when it answers 401, shows the sign-in page against
 * /v1/auth/*.
 *
 * The mode is discovered, not configured: a server without auth endpoints answers 404 to
 * /v1/auth/me, so the app keeps its demo gate while still reading live device data.
 * Nothing here is a security boundary — the server decides every request.
 */
export type SessionMode = 'demo' | 'api'

type State =
  | { k: 'checking' }
  // The mode travels with the state: after signing out of a demo session the sign-in page
  // must still show the demo notice, not the one that promises a real API call.
  | { k: 'anonymous'; mode: SessionMode }
  | { k: 'signedIn'; mode: SessionMode; admin: ApiAdmin | null }
  // A fresh installation without an admin runs the first-run wizard (pilot plan Task 5).
  | { k: 'setup' }

type Ctx = {
  mode: SessionMode
  admin: ApiAdmin | null
  signIn: (c: { email: string; password: string; totp?: string }) => Promise<void>
  signOut: () => void
}

const Ctx = createContext<Ctx | null>(null)

export function AuthSession({ children }: { children: ReactNode }) {
  const base = useMemo(resolveApiBase, [])
  const [state, setState] = useState<State>(() =>
    base ? { k: 'checking' } : { k: 'signedIn', mode: 'demo', admin: null })

  useEffect(() => {
    if (!base) return
    let cancelled = false
    const controller = new AbortController()
    const timer = setTimeout(() => controller.abort(), 6000)
    probeAuth(base, controller.signal)
      .then((session) => {
        if (cancelled) return
        if (session === undefined) setState({ k: 'signedIn', mode: 'demo', admin: null })
        else if (session === SETUP_REQUIRED) setState({ k: 'setup' })
        else if (session === null) setState({ k: 'anonymous', mode: 'api' })
        else setState({ k: 'signedIn', mode: 'api', admin: session.admin })
      })
      .catch(() => { if (!cancelled) setState({ k: 'anonymous', mode: 'api' }) })
      .finally(() => clearTimeout(timer))
    return () => { cancelled = true; clearTimeout(timer); controller.abort() }
  }, [base])

  // An authenticated call answered 401: the session expired or was revoked. Drop to the
  // sign-in page once, with a notice, instead of leaving every panel on "HTTP 401".
  const [expired, setExpired] = useState(false)
  useEffect(() => {
    const onExpired = () => {
      setState((s) => (s.k === 'signedIn' && s.mode === 'api' ? { k: 'anonymous', mode: 'api' } : s))
      setExpired(true)
    }
    window.addEventListener(SESSION_EXPIRED_EVENT, onExpired)
    return () => window.removeEventListener(SESSION_EXPIRED_EVENT, onExpired)
  }, [])

  const signIn = useCallback(async (c: { email: string; password: string; totp?: string }) => {
    if (!base) { setState({ k: 'signedIn', mode: 'demo', admin: null }); return }
    const session = await apiSignIn(base, { email: c.email, password: c.password, totp: c.totp ?? "" })
    setExpired(false)
    setState({ k: 'signedIn', mode: 'api', admin: session.admin })
  }, [base])

  const signOut = useCallback(() => {
    const apiWasSignedIn = state.k === 'signedIn' && state.mode === 'api'
    void (async () => {
      // Ask the server to revoke before flipping the UI. If that request fails the cookie
      // stays until it expires, so the next load could sign the user back in — the one
      // case worth telling an operator about (ADR 0022).
      if (apiWasSignedIn && base) {
        try {
          await apiSignOut(base)
        } catch {
          // Keep going: the user asked to leave, and the session expires on its own.
        }
      }
      // Signing out of a demo session must show the sign-in page too; only an API session
      // has to be revoked on the server first. The mode stays the one we were in.
      setState({ k: 'anonymous', mode: state.k === 'checking' || state.k === 'setup' ? 'api' : state.mode })
    })()
  }, [base, state])

  const [setupEmail, setSetupEmail] = useState('')
  // A one-time password link (pilot Task 6) works without a session, whatever the state.
  const [resetToken, setResetToken] = useState(() => resetTokenFromHash(window.location.hash))
  // Re-evaluate standalone hash routes (currently only #/partner) whenever the hash changes;
  // reading window.location.hash directly avoids stale state after router pushState navigations.
  const [, setHashTick] = useState(() => window.location.hash)
  useEffect(() => {
    const onNav = () => setHashTick(window.location.hash)
    window.addEventListener('hashchange', onNav)
    window.addEventListener('popstate', onNav)
    return () => {
      window.removeEventListener('hashchange', onNav)
      window.removeEventListener('popstate', onNav)
    }
  }, [])
  const partnerRoute = isPartnerHash(window.location.hash)
  const value = useMemo<Ctx>(() => ({
    mode: state.k === 'checking' || state.k === 'setup' ? 'api' : state.mode,
    admin: state.k === 'signedIn' ? state.admin : null,
    signIn,
    signOut,
  }), [state, signIn, signOut])

  return <Ctx.Provider value={value}>
    {resetToken !== null && base ? <ResetPasswordPage base={base} token={resetToken} onDone={(email) => {
      window.location.hash = '#/overview'
      setResetToken(null); setSetupEmail(email); setState({ k: 'anonymous', mode: 'api' })
    }} />
      : state.k === 'checking' ? <Checking />
      : state.k === 'setup' && base ? <SetupPage base={base} onDone={(email) => { setSetupEmail(email); setState({ k: 'anonymous', mode: 'api' }) }} />
      : state.k === 'anonymous'
        ? (partnerRoute
          ? <div className="min-h-screen bg-paper"><PartnerPage /></div>
          : <>{expired && <ExpiredNotice />}<LoginPage initialEmail={setupEmail} /></>)
      : children}
  </Ctx.Provider>
}

function ExpiredNotice() {
  const { t } = useTranslation()
  return <div role="alert" className="fixed inset-x-0 top-0 z-50 bg-safety px-4 py-2 text-center text-[13px] font-semibold text-ink">
    {t('auth.sessionExpired')}
  </div>
}

function Checking() {
  const { t } = useTranslation()
  return <div className="flex min-h-screen items-center justify-center bg-paper">
    <div className="flex items-center gap-3 text-ink-2">
      <LogoMark size={28} />
      <div>
        <MechLabel>{t('auth.checking')}</MechLabel>
        <span className="mt-1 block text-[13px]">{t('auth.checkingHint')}</span>
      </div>
    </div>
  </div>
}

export function useSession() {
  const ctx = useContext(Ctx)
  if (!ctx) throw new Error('AuthSession missing')
  return ctx
}
