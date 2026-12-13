import { createRoot } from 'react-dom/client'
import { App } from './App'
import './theme.css'
import './workspace.css'
import './mobile.css'

createRoot(document.getElementById('root')!).render(<App />)
