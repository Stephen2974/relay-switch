// Wails cancellation propagates to the context of a single Go binding call.
// Limit this affordance to network reads. File writes and recovery transactions
// must always finish (or leave an explicit encrypted recovery record).
const readLabels = new Map([
  ['workspaces/connect', '正在连接 SSH'],
  ['servers/check', '正在测试连接'],
  ['servers/probe', '正在读取主机指纹'],
  ['providers/models', '正在获取模型'],
])
type Read = { label: string; stop?: () => void }
type Task<T> = Promise<T> & { cancel?: () => PromiseLike<void> }
const listeners = new Set<() => void>()
let visible: Read | undefined

export const pendingRead = {
  subscribe(listener: () => void) {
    listeners.add(listener)
    return () => {
      listeners.delete(listener)
    }
  },
  get: () => visible,
}

function show(read?: Read) {
  visible = read
  for (const listener of listeners) listener()
}

export class CancelledRead extends Error {}

export async function watchRead<T>(op: string, task: Task<T>): Promise<T> {
  const label = readLabels.get(op)
  if (!label || !task.cancel) return task
  let cancelled = false
  let current: Read
  const stop = () => {
    if (cancelled || visible !== current) return
    cancelled = true
    current = { label }
    show(current)
    // The original promise below owns the outcome, including any cancel error.
    void Promise.resolve(task.cancel!()).catch(() => {})
  }
  current = { label, stop }
  // Most reads finish before a progress label is useful.
  const delay = setTimeout(() => show(current), 450)
  try {
    return await task
  } catch (err) {
    if (cancelled) throw new CancelledRead()
    throw err
  } finally {
    clearTimeout(delay)
    if (visible === current) show()
  }
}
