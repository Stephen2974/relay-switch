import { native } from './native'
import { CancelledRead, watchRead } from './pending'

export type Server = {
  id: string
  name: string
  host: string
  port: number
  username: string
  auth: 'agent' | 'key' | 'password'
  keyPath: string
  fingerprint: string
  tunnelPort: number
  tunnel: 'off' | 'connecting' | 'online' | 'retrying' | 'error'
  hasPassword: boolean
  hasPassphrase: boolean
  connected: boolean
  active: Partial<Record<Agent, string>>
}
export type Provider = {
  id: string
  name: string
  protocol: Protocol
  baseUrl: string
  hasKey: boolean
}
export type Route = {
  id: string
  name: string
  strategy: 'priority' | 'round_robin'
  targets: { providerId: string; model: string }[]
}
export type Profile = {
  id: string
  name: string
  agent: Agent
  mode: Mode
  providerId: string
  model: string
  routeId: string
  effort?: string
  haiku?: string
  sonnet?: string
  opus?: string
  hasConfig: boolean
  hasAuthConfig: boolean
}
export type History = {
  id: string
  serverId: string
  serverName: string
  profileId: string
  profileName: string
  agent: Agent
  time: string
  action: 'deploy' | 'rollback' | 'restore'
  paths: string[]
  batchId?: string
  canRollback: boolean
}
export type Stats = {
  requests: number
  failures: number
  active: number
  inputTokens: number
  outputTokens: number
  events: {
    time: string
    route: string
    provider: string
    model: string
    status: number
    latencyMs: number
  }[]
  cooldowns: { providerId: string; model: string; seconds: number }[]
}
export type AgentStatus = {
  exists: boolean
  valid: boolean
  modified: boolean
  portMismatch?: boolean
  outdated: boolean
  error?: string
  model: string
  provider: string
  profileId?: string
  effort: string
  haiku: string
  sonnet: string
  opus: string
}
export type Workspace = {
  id: string
  name: string
  local: boolean
  online: boolean
  endpoint: string
  tunnel: Server['tunnel']
  agents: Partial<Record<Agent, AgentStatus>>
}
export type Preset = {
  id: string
  name: string
  picks: Partial<Record<Agent, string>>
}
export type Selection =
  | { profileId: string }
  | { presetId: string }
  | { restoreAgent: Agent }
  | {
      quick: {
        agent: Agent
        providerId?: string
        model?: string
        routeId?: string
        gateway?: boolean
        effort?: string
      }
    }
export type State = {
  version: string
  platform: 'windows' | 'linux' | 'darwin'
  workspace: Workspace
  gatewayOnline: boolean
  presets: Preset[]
  rememberAvailable: boolean
  remembered: boolean
  vaultBytes?: number
  historyCount?: number
  initialized: boolean
  unlocked: boolean
  gatewayPort: number
  servers: Server[]
  providers: Provider[]
  routes: Route[]
  profiles: Profile[]
  keys: { id: string; label: string; routeId: string; created: string }[]
  pending?: null | {
    serverId: string
    serverName: string
    profileName: string
    agent: string
    paths: string[]
  }
  history: History[]
  stats: Stats
}
export type Preview = {
  restoreCount?: number
  previewId: string
  name: string
  quickSafe: boolean
  created: boolean
  createdRoute: boolean
  choices: { agent: Agent; id: string; name: string; mode: Mode; model: string }[]
  files: { agent: Agent; path: string; before: string | null; after: string | null; changed: boolean }[]
  warnings: string[]
}
export const protocols = {
  openai: 'OpenAI Responses',
  chat: 'OpenAI Chat Completions',
  anthropic: 'Anthropic Messages',
  gemini: 'Gemini',
}

export const historyActions = { deploy: '切换到', rollback: '撤销', restore: '恢复原配置' }
export type Protocol = keyof typeof protocols
export const agentInfo = {
  claude: { name: 'Claude Code', protocol: 'anthropic', path: '.claude/settings.json', authPath: '' },
  codex: { name: 'Codex', protocol: 'openai', path: '.codex/config.toml', authPath: '.codex/auth.json' },
  opencode: { name: 'OpenCode', protocol: 'chat', path: '.config/opencode/opencode.json', authPath: '' },
  gemini: { name: 'Gemini CLI', protocol: 'gemini', path: '.gemini/.env', authPath: '.gemini/settings.json' },
} as const
export type Agent = keyof typeof agentInfo
export const agents: Agent[] = ['claude', 'codex', 'gemini', 'opencode']
export const modes = { direct: '直连供应商', gateway: '网关路由', custom: '自定义文件' }
export type Mode = keyof typeof modes
export const tunnelNames = {
  off: '未开启',
  online: '在线',
  connecting: '连接中',
  retrying: '重连中',
  error: '连接失败',
}

export function compatible(agent: Agent, route: Route, providers: Provider[]) {
  return (
    route.targets.length > 0 &&
    route.targets.every((target) => {
      const source = providers.find((item) => item.id === target.providerId)
      return source && (source.protocol === 'gemini') === (agent === 'gemini')
    })
  )
}

export function profileTarget(profile: Profile, state: State) {
  if (profile.mode === 'custom') {
    const info = agentInfo[profile.agent]
    return (
      [profile.hasConfig ? info.path : '', profile.hasAuthConfig ? info.authPath : '']
        .filter(Boolean)
        .map((path) => '~/' + path)
        .join(' · ') || '~/' + info.path
    )
  }
  if (profile.mode === 'gateway')
    return state.routes.find((r) => r.id === profile.routeId)?.name || '找不到路由组'
  const source = state.providers.find((p) => p.id === profile.providerId)
  return (source?.name || '找不到供应商') + ' / ' + profile.model
}

export function formatTime(iso: string) {
  const date = new Date(iso)
  if (Number.isNaN(date.valueOf())) return '—'
  return date.toLocaleString('zh-CN', {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    hour12: false,
  })
}

export class ApiError extends Error {
  constructor(
    message: string,
    public status: number = 0,
  ) {
    super(message)
  }
}

export async function request<T = unknown>(path: string, body: object = {}): Promise<T> {
  let reply: Awaited<ReturnType<typeof native.request>>
  try {
    reply = await watchRead(path, native.request(path, body))
  } catch (reason) {
    if (reason instanceof CancelledRead) throw new ApiError('已取消操作。', 499)
    throw new ApiError('无法连接桌面应用，请重新打开 Relay Switch。')
  }
  const { status, data } = reply
  if (status !== 200) {
    let message = typeof data?.detail === 'string' ? data.detail : '操作未完成，请重试。'
    for (const [key, value] of Object.entries(body)) {
      if (
        /^(apiKey|password|passphrase|config|authConfig)$/i.test(key) &&
        typeof value === 'string' &&
        value
      ) {
        message = message.replaceAll(value, '••••••')
      }
    }
    throw new ApiError(message.slice(0, 500), status)
  }
  return data as T
}

export function workspaceLabel(state: State) {
  const { workspace: w } = state
  return w.local ? '本机' : w.name + ' · ' + w.endpoint
}
