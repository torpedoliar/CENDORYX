import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { RouterProvider } from '@tanstack/react-router'
import '@fontsource/barlow/400.css'
import '@fontsource/barlow/500.css'
import '@fontsource/barlow/600.css'
import '@fontsource/barlow/700.css'
import '@fontsource/barlow-condensed/500.css'
import '@fontsource/barlow-condensed/600.css'
import '@fontsource/jetbrains-mono/400.css'
import '@fontsource/jetbrains-mono/500.css'
import './styles/index.css'
import './i18n'
import { PrefsProvider } from './lib/prefs'
import { ToastProvider } from './app/toast'
import { ReleaseProvider } from './app/releases'
import { AuthSession } from './app/AuthSession'
import { TaxonomyProvider } from './app/Taxonomy'
import { router } from './app/router'

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <PrefsProvider>
      <ToastProvider>
        <ReleaseProvider><AuthSession><TaxonomyProvider><RouterProvider router={router} /></TaxonomyProvider></AuthSession></ReleaseProvider>
      </ToastProvider>
    </PrefsProvider>
  </StrictMode>,
)
