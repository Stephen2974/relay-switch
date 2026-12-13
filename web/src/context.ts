import { createContext, useContext } from 'react'
import type {
  Agent,
  Preset,
  Selection,
  History,
  Mode,
  Preview,
  Profile,
  Provider,
  Protocol,
  Route,
  Server,
  State,
} from './api'

export type Page = 'agents' | 'profiles' | 'history' | 'providers' | 'routes' | 'gateway'
export type Collection = 'servers' | 'profiles' | 'providers' | 'routes' | 'keys' | 'presets'
export type DialogSpec =
  | { kind: 'server'; item?: Server; select?: boolean }
  | {
      kind: 'profile'
      item?: Profile
      mode?: Mode
      select?: boolean
      agent?: Agent
      routeId?: string
      providerId?: string
      model?: string
      duplicate?: boolean
    }
  | { kind: 'provider'; item?: Provider; protocol?: Protocol }
  | { kind: 'route'; item?: Route }
  | { kind: 'delete'; name: string; collection: Collection; id: string }
  | { kind: 'connect' | 'settings' | 'switcher' | 'quit' | 'trim' }
  | { kind: 'pick'; agent: Agent; providerId?: string }
  | { kind: 'preset'; item?: Preset }
  | { kind: 'capture'; agent: Agent }
  | { kind: 'preview'; preview: Preview; targetId: string; selection: Selection }
  | { kind: 'unlock'; then?: DialogSpec }
  | { kind: 'rollback'; item: History }
  | { kind: 'key' | 'lock' | 'discard' }
  | { kind: 'token'; token: string; label: string }
  | { kind: 'stopTunnel'; item: Server }
export type Actions = {
  busy: string
  error: string
  run: (label: string, fn: () => Promise<void>) => Promise<void>
}
export type Session = Actions & {
  state: State
  open: (dialog: DialogSpec) => void
  close: () => void
  replace: (dialog: DialogSpec) => void
  notice: (text: string) => void
  navigate: (page: Page) => void
  mutate: (path: string, body: object, success: string, done?: (savedId?: string) => void) => void
  connect: (id?: string) => void
  review: (selection: Selection, forcePreview?: boolean) => void
  refresh: () => void
  reset: () => void
  // Refresh after an acknowledged write. The app retries only the read.
  reload: (completed?: string) => Promise<State>
  selectServer: (id: string) => void
  selectProfile: (id: string) => void
  selectedServer?: Server
  selectedProfile?: Profile
}
export const SessionContext = createContext<Session | null>(null)
export const useSession = () => useContext(SessionContext)!
