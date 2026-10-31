import { createContext, useContext, useState, type ReactNode } from 'react'
import { LoginPage } from '../pages/auth/LoginPage'

const Ctx = createContext<{ signOut: () => void } | null>(null)
/** Demonstration gate only; deliberately not persisted or used as a security boundary. */
export function DemoSession({ children }: { children: ReactNode }) {
  const [signedIn, setSignedIn] = useState(true)
  return <Ctx.Provider value={{ signOut: () => setSignedIn(false) }}>
    {signedIn ? children : <LoginPage onEnter={() => setSignedIn(true)} />}
  </Ctx.Provider>
}
export function useDemoSession() { const ctx = useContext(Ctx); if (!ctx) throw new Error('DemoSession missing'); return ctx }
