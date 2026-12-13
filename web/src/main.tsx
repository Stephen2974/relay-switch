import { createRoot } from 'react-dom/client'
import { App } from './App'
import './theme.css'
import './workspace.css'
import { applyTheme, getTheme } from './Vault'
applyTheme(getTheme())
window.matchMedia('(prefers-color-scheme: dark)').addEventListener('change', () => {
  if (getTheme() === 'system') applyTheme('system')
})
window.addEventListener('dragover', (e) => e.preventDefault())
window.addEventListener('drop', (e) => e.preventDefault())

createRoot(document.getElementById('root')!).render(<App />)
