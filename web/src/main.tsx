import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import '@fontsource/ibm-plex-sans/latin-400.css'
import '@fontsource/ibm-plex-sans/latin-ext-400.css'
import '@fontsource/ibm-plex-sans/latin-500.css'
import '@fontsource/ibm-plex-sans/latin-ext-500.css'
import '@fontsource/ibm-plex-sans/latin-600.css'
import '@fontsource/ibm-plex-sans/latin-ext-600.css'
import '@fontsource/ibm-plex-sans/latin-700.css'
import '@fontsource/ibm-plex-sans/latin-ext-700.css'
import '@fontsource/ibm-plex-mono/latin-400.css'
import '@fontsource/ibm-plex-mono/latin-ext-400.css'
import '@fontsource/ibm-plex-mono/latin-500.css'
import '@fontsource/ibm-plex-mono/latin-ext-500.css'
import '@fontsource/ibm-plex-mono/latin-600.css'
import '@fontsource/ibm-plex-mono/latin-ext-600.css'
import './styles/design.css'
import './styles/app.css'
import './styles/toolbox.css'
import '@xterm/xterm/css/xterm.css'
import { App } from './App'
import { holdPresses } from './lib/heldPress'

const root = document.getElementById('root')
if (!root) throw new Error('missing #root')
// A click is not lost when what loads in a drawer or dialog moves its button (check-20).
holdPresses()
createRoot(root).render(
  <StrictMode>
    <App />
  </StrictMode>,
)
