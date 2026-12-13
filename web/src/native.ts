import { Call, Events, Window } from '@wailsio/runtime'

const invoke = <T>(method: string, ...args: unknown[]): Promise<T> & { cancel?: () => PromiseLike<void> } =>
  Call.ByName('main.Desktop.' + method, ...args)

export const native = {
  request: (path: string, args: object) =>
    invoke<{ status: number; data: Record<string, unknown> }>('Request', path, JSON.stringify(args)),
  onCommand: (handler: (name: string) => void) =>
    Events.On('relay:command', (event) => handler(String(event.data))),
  background: (enabled: boolean) => invoke<void>('Background', enabled),
  retryGateway: () => invoke<boolean>('RetryGateway'),
  pickIdentity: () => invoke<string>('PickIdentity'),
  quit: () => invoke<void>('Quit'),
  minimize: () => Window.Minimise(),
  maximize: () => Window.ToggleMaximise(),
  close: () => Window.Close(),
}
