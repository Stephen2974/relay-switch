import { createContext, useContext } from 'react'
import type { History, Mode, Preview, Profile, Provider, Protocol, Route, Server, State } from './api'

export type Page = 'deploy' | 'servers' | 'profiles' | 'history' | 'providers' | 'routes' | 'gateway'
export type Collection = 'servers' | 'profiles' | 'providers' | 'routes' | 'keys'
export type DialogSpec =
  | { kind: 'server', item?: Server, select?: boolean }
  | { kind: 'profile', item?: Profile, select?: boolean, mode?: Mode }
  | { kind: 'provider', item?: Provider, protocol?: Protocol }
  | { kind: 'route', item?: Route }
  | { kind: 'delete', name: string, collection: Collection, id: string }
  | { kind: 'select', resource: 'server' | 'profile' }
  | { kind: 'preview', server: Server, profile: Profile, preview: Preview }
  | { kind: 'rollback', item: History }
  | { kind: 'key' | 'lock' | 'discard' }
  | { kind: 'token', token: string, label: string }
  | { kind: 'stopTunnel', item: Server }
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
  selectServer: (id: string) => void
  selectProfile: (id: string) => void
  selectedServer?: Server
  selectedProfile?: Profile
}
export const SessionContext = createContext<Session | null>(null)
export const useSession = () => useContext(SessionContext)!
