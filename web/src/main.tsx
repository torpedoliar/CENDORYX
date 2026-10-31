import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import '@fontsource/barlow/400.css'
import '@fontsource/barlow/500.css'
import '@fontsource/barlow/600.css'
import '@fontsource/barlow/700.css'
import '@fontsource/barlow-condensed/500.css'
import '@fontsource/barlow-condensed/600.css'
import '@fontsource/jetbrains-mono/400.css'
import '@fontsource/jetbrains-mono/500.css'
import './styles/index.css'
import { PrefsProvider } from './lib/prefs'
import { StyleTile } from './styletile/StyleTile'

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <PrefsProvider>
      <StyleTile />
    </PrefsProvider>
  </StrictMode>,
)
