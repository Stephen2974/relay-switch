// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { App } from './App'
import {
  agentInfo,
  request,
  type AgentStatus,
  type History,
  type Preview,
  type Profile,
  type Provider,
  type Route,
  type Server,
  type State,
  type Workspace,
} from './api'
import { native } from './native'

// Replace the desktop boundary only. Requests still go through the production
// serializer-facing API, including status handling and redaction.
vi.mock('./native', () => ({
  native: {
    request: vi.fn(),
    onCommand: vi.fn(),
    background: vi.fn(),
    retryGateway: vi.fn(),
    pickIdentity: vi.fn(),
    quit: vi.fn(),
    minimize: vi.fn(),
    maximize: vi.fn(),
    close: vi.fn(),
  },
}))
vi.setConfig({ testTimeout: 30000 })

const host: Server = {
  id: 'ssh-a',
  name: '研发机',
  host: 'build.example',
  port: 22,
  username: 'dev',
  auth: 'agent',
  keyPath: '',
  fingerprint: 'SHA256:' + 'x'.repeat(43),
  tunnelPort: 17431,
  tunnel: 'off',
  hasPassword: false,
  hasPassphrase: false,
  connected: false,
  active: {},
}
const provider: Provider = {
  id: 'upstream',
  name: '团队 API',
  protocol: 'openai',
  baseUrl: 'https://upstream.example/v1',
  hasKey: true,
}
const route: Route = {
  id: 'route-a',
  name: 'coding',
  strategy: 'priority',
  targets: [{ providerId: provider.id, model: 'fast' }],
}
const codex: Profile = {
  id: 'code-a',
  name: '开发配置',
  agent: 'codex',
  mode: 'direct',
  providerId: provider.id,
  model: 'fast',
  routeId: '',
  hasConfig: false,
  hasAuthConfig: false,
}
const claude: Profile = {
  ...codex,
  id: 'code-b',
  name: '审查配置',
  agent: 'claude',
  mode: 'gateway',
  providerId: '',
  model: '',
  routeId: route.id,
}
const empty: AgentStatus = {
  exists: false,
  valid: false,
  modified: false,
  outdated: false,
  provider: '',
  model: '',
  effort: '',
  haiku: '',
  sonnet: '',
  opus: '',
}
const localID = 'local-fixture'
const local = (): Workspace => ({
  id: localID,
  name: '本机',
  endpoint: '~/home',
  local: true,
  online: true,
  tunnel: 'off',
  agents: {
    claude: empty,
    codex: { ...empty, exists: true, valid: true, model: 'local-model', effort: 'high' },
    gemini: empty,
    opencode: empty,
  },
})
const remote = (): Workspace => ({
  ...local(),
  id: host.id,
  name: host.name,
  endpoint: 'dev@build.example:22',
  local: false,
  agents: { ...local().agents, codex: { ...empty, exists: true, valid: true, model: 'remote-model' } },
})
const historyItem: History = {
  id: 'change-a',
  serverId: host.id,
  serverName: '原主机名',
  profileId: codex.id,
  profileName: codex.name,
  agent: 'codex',
  action: 'deploy',
  time: '2026-01-23T08:00:00Z',
  paths: ['.codex/config.toml'],
  canRollback: true,
}
function preview(profiles = [codex], options: Partial<Preview> = {}): Preview {
  return {
    previewId: 'opaque-id',
    name: profiles[0].name,
    quickSafe: false,
    created: false,
    createdRoute: false,
    warnings: [],
    choices: profiles.map(({ agent, id, name, mode, model }) => ({ agent, id, name, mode, model })),
    files: profiles.map(({ agent }) => ({
      agent,
      path: agentInfo[agent].path,
      before: null,
      after: agent + ' masked preview',
      changed: true,
    })),
    ...options,
  }
}

let state: State
let command: ((name: string) => void) | undefined
const respond: Record<string, () => object | void> = {}
const bodies = (path: string) =>
  vi
    .mocked(native.request)
    .mock.calls.filter(([p]) => p === path)
    .map(([, body]) => body)
const button = (label: string) =>
  (screen.queryByText(label, { selector: 'button' }) ??
    screen.getByRole('button', { name: label })) as HTMLButtonElement
const field = (label: string) => screen.getByLabelText(label) as HTMLInputElement
const dialog = (name: string) => within(screen.getByRole('dialog', { name }))
function change(target: string | Element, value: string) {
  fireEvent.change(typeof target === 'string' ? field(target) : target, { target: { value } })
}
// Flush the in-memory IPC and the subsequent state refresh together.
async function launch() {
  await act(async () => {
    render(<App />)
  })
}
async function press(target: string | Element) {
  await act(async () => {
    fireEvent.click(typeof target === 'string' ? button(target) : target)
  })
}
async function hotkey(key: string, shiftKey = false) {
  await act(async () => {
    fireEvent.keyDown(document, { key, shiftKey, ctrlKey: true })
  })
}
async function poll() {
  await act(async () => {
    fireEvent(document, new Event('visibilitychange'))
  })
}

// Called from an acknowledged change, immediately before App requests state.
function loseRefresh(count = 2) {
  for (let i = 0; i < count; i++)
    vi.mocked(native.request).mockRejectedValueOnce(new Error('state unavailable'))
}

beforeEach(() => {
  vi.resetAllMocks()
  vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new Error('Unexpected network request')))
  state = {
    version: '0.3.0',
    platform: 'windows',
    workspace: local(),
    gatewayOnline: true,
    gatewayPort: 17431,
    initialized: true,
    unlocked: true,
    rememberAvailable: true,
    remembered: false,
    pending: null,
    servers: [],
    providers: [],
    profiles: [],
    routes: [],
    history: [],
    presets: [],
    keys: [],
    stats: {
      requests: 0,
      failures: 0,
      active: 0,
      events: [],
      inputTokens: 0,
      outputTokens: 0,
      cooldowns: [],
    },
  }
  vi.mocked(native.onCommand).mockImplementation((handler) => {
    command = handler
    return () => {
      command = undefined
    }
  })
  vi.mocked(native.background).mockResolvedValue(undefined)
  vi.mocked(native.request).mockImplementation(async (path) => {
    const result = path === 'state' ? state : respond[path]?.()
    // Snapshot the simulated backend. A transport disconnect or vault change
    // must not mutate the already rendered UI until the next state refresh.
    return { status: 200, data: JSON.parse(JSON.stringify(result ?? { ok: true })) }
  })
})
afterEach(() => {
  cleanup()
  expect(fetch).not.toHaveBeenCalled()
  expect(command).toBeUndefined()
  for (const key of Object.keys(respond)) delete respond[key]
  localStorage.clear()
  sessionStorage.clear()
  delete document.documentElement.dataset.theme
  vi.unstubAllGlobals()
})

describe('桌面启动与保险库', () => {
  it.each(['manual', 'poll'])(
    'runs first-time discovery once after a failed startup and %s retry',
    async (retry) => {
      state.initialized = state.unlocked = false
      state.workspace.agents = {}
      vi.mocked(native.request).mockRejectedValueOnce(new Error('desktop is starting'))
      respond.inspect = () => {
        state.workspace = local()
      }
      await launch()
      expect(screen.getByText('无法连接桌面服务。')).toBeTruthy()
      if (retry === 'manual') await press('重新连接')
      else {
        vi.mocked(native.request).mockRejectedValueOnce(new Error('still starting'))
        await press('重新连接')
        expect(screen.getByText('无法连接桌面服务。')).toBeTruthy()
        await poll()
      }
      expect(screen.getByText('local-model')).toBeTruthy()
      await poll()
      expect(bodies('inspect')).toEqual([{ serverId: localID }])
      expect(native.background).toHaveBeenCalledOnce()
      expect(screen.queryByRole('alert')).toBeNull()
    },
  )

  it('recovers from an initial inspection failure with a visible refresh action', async () => {
    state.initialized = state.unlocked = false
    state.workspace.agents = {}
    respond.inspect = () => {
      throw new Error('internal failure')
    }
    await launch()
    expect(screen.getByRole('alert').textContent).toContain('刷新当前配置')
    respond.inspect = () => {
      state.workspace = local()
    }
    await press('刷新当前配置')
    expect(screen.getByText('local-model')).toBeTruthy()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('moves focus through enabled Agent actions and restores it on Escape', async () => {
    await launch()
    const trigger = button('Claude Code 更多操作')
    trigger.focus()
    fireEvent.keyDown(trigger, { key: 'ArrowDown' })
    expect(document.activeElement).toBe(button('新建配置'))
    expect(button('保存当前文件').disabled).toBe(true)
    fireEvent.keyDown(document.activeElement!, { key: 'ArrowUp' })
    expect(document.activeElement).toBe(button('导入文件'))
    fireEvent.keyDown(document.activeElement!, { key: 'Escape' })
    expect(document.activeElement).toBe(trigger)
    expect(trigger.getAttribute('aria-expanded')).toBe('false')
  })

  it('returns to the invoking control and preserves the search when a nested dialog is cancelled', async () => {
    await launch()
    const trigger = button('切换 Codex 配置')
    trigger.focus()
    await press(trigger)
    const search = field('搜索配置、路由组或供应商')
    change(search, 'existing query')
    const startImport = button('导入配置文件')
    startImport.focus()
    await press(startImport)
    field('配置名称').focus()
    await act(async () => {
      fireEvent(screen.getByRole('dialog', { name: '新建配置' }), new Event('cancel', { cancelable: true }))
    })
    expect(search.value).toBe('existing query')
    expect(document.activeElement === startImport).toBe(true)
    await press('关闭')
    expect(document.activeElement === trigger).toBe(true)
    expect(bodies('profiles/save')).toEqual([])
  })

  it('shows all local Agents before setup and resumes the requested capture after creating the vault', async () => {
    state.initialized = state.unlocked = false
    state.workspace.agents = {}
    respond.inspect = () => {
      state.workspace = local()
    }
    respond.unlock = () => {
      state.initialized = state.unlocked = true
    }
    await launch()
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(screen.getByRole('heading', { name: '本机' })).toBeTruthy()
    for (const { name } of Object.values(agentInfo))
      expect(button('切换 ' + name + ' 配置').disabled).toBe(false)
    expect(screen.getByText('high')).toBeTruthy()
    expect(screen.getByText('local-model')).toBeTruthy()
    await press('切换 Codex 配置')
    expect(native.request).toHaveBeenCalledWith('inspect', { serverId: localID })
    expect(vi.mocked(native.request).mock.calls.every(([p]) => p === 'state' || p === 'inspect')).toBe(true)
    await press('保存当前文件')
    const setup = dialog('保护你的配置')
    change(setup.getByPlaceholderText('至少 8 个字符'), 'fixture-password')
    change(setup.getByPlaceholderText('再输入一次'), 'wrong-password')
    await press('创建并继续')
    expect(setup.getByRole('alert').textContent).toContain('不一致')
    expect(bodies('unlock')).toEqual([])
    change(setup.getByPlaceholderText('再输入一次'), 'fixture-password')
    await press(setup.getByRole('checkbox'))
    await press('创建并继续')
    expect(bodies('unlock')).toEqual([{ password: 'fixture-password', remember: true }])
    const capture = dialog('保存当前文件')
    expect((capture.getByRole('checkbox') as HTMLInputElement).checked).toBe(false)
    expect(bodies('profiles/capture')).toEqual([])
    change('配置名称', '本机快照')
    await press('保存到配置库')
    expect(bodies('profiles/capture')).toEqual([
      { serverId: localID, agent: 'codex', name: '本机快照', includeAuth: false },
    ])
    expect(bodies('switch')).toEqual([])
  })

  it('blocks inspection while locked and discards the open modal on a native lock event', async () => {
    state.unlocked = false
    respond.unlock = () => {
      state.unlocked = true
    }
    await launch()
    await hotkey('k')
    expect(screen.queryByRole('navigation')).toBeNull()
    expect(bodies('inspect')).toEqual([])
    change(screen.getByPlaceholderText('输入主密码'), 'valid-password')
    await press('解锁')
    await act(async () => command?.('connect'))
    expect(dialog('连接服务器').getByText('SSH 主机')).toBeTruthy()
    state.unlocked = false
    await act(async () => command?.('locked'))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(screen.getByText('解锁 Relay Switch')).toBeTruthy()
    expect(screen.queryByText('local-model')).toBeNull()
  })

  it('delegates native window and tray controls, guards modal shortcuts and confirms a manual lock', async () => {
    respond.lock = () => {
      state.unlocked = false
    }
    await launch()
    await press('最小化')
    await press('最大化或还原')
    expect(native.minimize).toHaveBeenCalledOnce()
    expect(native.maximize).toHaveBeenCalledOnce()
    await hotkey(',')
    await press(field('关闭窗口后保留在托盘'))
    expect(native.background).toHaveBeenLastCalledWith(true)
    expect(localStorage.getItem('relay.tray')).toBe('true')
    await hotkey('l')
    await hotkey('k')
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
    await press('关闭')
    await hotkey('r')
    expect(bodies('inspect').at(-1)).toEqual({ serverId: localID })
    await hotkey('l')
    expect(bodies('lock')).toEqual([])
    await press('锁定')
    expect(bodies('lock')).toEqual([{}])
    expect(screen.getByText('解锁 Relay Switch')).toBeTruthy()
  })

  it('redacts submitted secrets, preserves response status and suppresses raw IPC errors', async () => {
    const secrets = {
      apiKey: 'api-123',
      password: 'pwd-123',
      passphrase: 'ssh-123',
      config: 'file-123',
      authConfig: 'auth-123',
    }
    vi.mocked(native.request).mockResolvedValueOnce({
      status: 400,
      data: { detail: '无效 ' + Object.values(secrets).join(' ') },
    })
    await expect(request('profiles/save', secrets)).rejects.toMatchObject({
      status: 400,
      message: '无效 ' + Array(5).fill('••••••').join(' '),
    })
    vi.mocked(native.request).mockRejectedValueOnce(new Error('bad api-123'))
    await expect(request('providers/save', { apiKey: secrets.apiKey })).rejects.toThrow(
      '无法连接桌面应用，请重新打开 Relay Switch。',
    )
  })
})

describe('SSH 工作区与恢复', () => {
  it('saves a file imported while offline without previewing it even if SSH comes back', async () => {
    state.servers = [host]
    state.workspace = { ...remote(), online: false }
    respond['profiles/save'] = () => {
      state.workspace = remote()
      return { id: codex.id }
    }
    await launch()
    await press('Codex 更多操作')
    await press('导入文件')
    change('配置名称', '离线导入')
    change('.codex/config.toml', 'model = "offline"')
    await press('保存配置')
    expect(bodies('profiles/save')[0]).toMatchObject({ name: '离线导入', mode: 'custom' })
    expect(screen.getByText('SSH 已连接')).toBeTruthy()
    expect(bodies('preview')).toEqual([])
    expect(bodies('switch')).toEqual([])
  })

  it.each(['offline', 'local'])(
    'skips the follow-up preview when saving a draft as SSH changes to %s',
    async (next) => {
      state.servers = [host]
      state.workspace = remote()
      state.providers = [provider]
      respond['profiles/save'] = () => {
        state.workspace = next === 'offline' ? { ...remote(), online: false } : local()
        return { id: codex.id }
      }
      await launch()
      await press('Codex 更多操作')
      await press('新建配置')
      change('配置名称', codex.name)
      change('模型 ID', codex.model)
      await press('保存配置')
      expect(screen.getByText('配置已保存')).toBeTruthy()
      expect(bodies('preview')).toEqual([])
      expect(screen.queryByRole('alert')).toBeNull()
    },
  )

  it('keeps a pending file capture bound to its original SSH workspace', async () => {
    state.servers = [host]
    state.workspace = remote()
    await launch()
    await press('Codex 更多操作')
    await press('保存当前文件')
    expect(button('保存到配置库').disabled).toBe(false)
    state.workspace = local()
    await poll()
    expect(button('保存到配置库').disabled).toBe(true)
    fireEvent.submit(button('保存到配置库').form!)
    expect(bodies('profiles/capture')).toEqual([])
  })

  it('pins a fingerprint to the endpoint and connects to the newly saved server by ID', async () => {
    respond['servers/probe'] = () => ({ fingerprint: host.fingerprint })
    respond['servers/save'] = () => {
      state.servers = [{ ...host, id: 'unrelated', name: '另一台' }, host]
      return { id: host.id }
    }
    respond['workspaces/connect'] = () => {
      state.workspace = remote()
    }
    vi.mocked(native.pickIdentity).mockResolvedValue('~/.ssh/example')
    await launch()
    await hotkey('P', true)
    await press('添加 SSH 服务器')
    change('服务器名称', host.name)
    change('SSH 用户名', host.username)
    change('身份验证方式', 'key')
    await press('浏览')
    expect(field('私钥路径').value).toBe('~/.ssh/example')
    change('主机地址', 'first.example')
    await press('读取指纹')
    expect(button('保存并连接').disabled).toBe(true)
    await press(screen.getByRole('checkbox'))
    expect(button('保存并连接').disabled).toBe(false)
    change('主机地址', host.host)
    expect(button('保存并连接').disabled).toBe(true)
    await press('读取指纹')
    expect(bodies('servers/probe')).toEqual([
      { host: 'first.example', port: 22 },
      { host: host.host, port: 22 },
    ])
    await press(screen.getByRole('checkbox'))
    await press('保存并连接')
    expect(bodies('servers/save')[0]).toMatchObject({
      host: host.host,
      fingerprint: host.fingerprint,
      auth: 'key',
      keyPath: '~/.ssh/example',
    })
    expect(bodies('workspaces/connect')).toEqual([{ serverId: host.id }])
    expect(screen.getByText('SSH 已连接')).toBeTruthy()
    expect(screen.getByText('remote-model')).toBeTruthy()
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('connects from the keyboard only on a unique explicit host match, with a safe path back', async () => {
    state.servers = [host, { ...host, name: '另一台', id: 'ssh-b', host: 'other.example' }]
    respond['workspaces/connect'] = () => {
      state.workspace = remote()
    }
    respond['workspaces/local'] = () => {
      state.workspace = local()
    }
    await launch()
    await hotkey('P', true)
    const search = field('搜索主机、用户名或地址')
    expect(document.activeElement === search).toBe(true)
    fireEvent.keyDown(search, { key: 'ArrowDown' })
    expect(document.activeElement === screen.getByText(host.name).closest('button')).toBe(true)
    fireEvent.keyDown(document.activeElement!, { key: 'ArrowUp' })
    expect(document.activeElement === search).toBe(true)
    change(search, 'dev@')
    fireEvent.keyDown(search, { key: 'Enter' })
    change(search, 'dev@build')
    fireEvent.keyDown(search, { key: 'Enter', isComposing: true })
    fireEvent.keyDown(search, { key: 'Enter', repeat: true })
    expect(bodies('workspaces/connect')).toEqual([])
    await act(async () => {
      fireEvent.keyDown(search, { key: 'Enter' })
    })
    expect(bodies('workspaces/connect')).toEqual([{ serverId: host.id }])
    await hotkey('P', true)
    const remoteSearch = field('搜索主机、用户名或地址')
    change(remoteSearch, 'no-match')
    fireEvent.keyDown(remoteSearch, { key: 'Enter' })
    change(remoteSearch, host.name)
    fireEvent.keyDown(remoteSearch, { key: 'Enter' })
    expect(bodies('workspaces/connect')).toHaveLength(1)
    expect(bodies('workspaces/local')).toEqual([])
    change(remoteSearch, '本机')
    await act(async () => {
      fireEvent.keyDown(remoteSearch, { key: 'Enter' })
    })
    expect(bodies('workspaces/local')).toEqual([{}])
    expect(screen.getByText('local-model')).toBeTruthy()
  })

  it('invalidates an open preview on disconnect, staying offline until an explicit return to this machine', async () => {
    state.servers = [host]
    state.profiles = [codex]
    state.providers = [provider]
    respond['workspaces/connect'] = () => {
      state.workspace = remote()
    }
    respond['workspaces/local'] = () => {
      state.workspace = local()
    }
    // Even an incorrectly trusted remote preview must wait for confirmation.
    respond.preview = () => preview([codex], { quickSafe: !state.workspace.local })
    await launch()
    await press('连接服务器')
    change('搜索主机、用户名或地址', 'dev@build')
    await press(screen.getByText(host.name))
    await press('切换 Codex 配置')
    await press(screen.getByText(codex.name))
    expect(bodies('preview')).toEqual([{ serverId: host.id, profileId: codex.id }])
    expect(button('确认切换').disabled).toBe(false)
    state.workspace.online = false
    await poll()
    expect(screen.getByText(/目标已改变或断开/)).toBeTruthy()
    expect(button('确认切换').disabled).toBe(true)
    await press('确认切换')
    await press('取消')
    await press('关闭')
    await hotkey('k')
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(screen.getByText('SSH 已断开')).toBeTruthy()
    expect(button('切换 Codex 配置').disabled).toBe(true)
    await press('配置库')
    expect(button('切换').disabled).toBe(true)
    expect(button('预览 ' + codex.name).disabled).toBe(true)
    expect(bodies('switch')).toEqual([])
    expect(bodies('workspaces/local')).toEqual([])
    await press('Agent')
    await press('返回本机')
    expect(bodies('workspaces/local')).toEqual([{}])
    expect(screen.getByText('local-model')).toBeTruthy()
    await press('切换 Codex 配置')
    await press(screen.getByText(codex.name))
    expect(bodies('preview').at(-1)).toEqual({ serverId: localID, profileId: codex.id })
    expect(bodies('switch')).toEqual([])
  })

  it('allows credential repair during recovery, then reconnects before offering restore', async () => {
    state.servers = [host]
    state.pending = {
      serverId: host.id,
      serverName: '原名',
      profileName: '默认配置',
      agent: 'codex',
      paths: historyItem.paths,
    }
    respond['workspaces/connect'] = () => {
      state.workspace = remote()
    }
    respond.recover = () => {
      state.pending = null
    }
    await launch()
    await hotkey('k')
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(screen.queryByText('检查并恢复')).toBeNull()
    await press('更新 SSH 凭据')
    for (const name of ['服务器名称', 'SSH 用户名', '主机地址', 'SSH 端口'])
      expect(field(name).readOnly).toBe(true)
    change('身份验证方式', 'password')
    change(screen.getByPlaceholderText('输入服务器登录密码'), 'test-secret')
    await press('保存更改')
    expect(bodies('servers/save')[0]).toMatchObject({
      id: host.id,
      password: 'test-secret',
      fingerprint: host.fingerprint,
    })
    await press('放弃备份')
    expect(bodies('recover')).toEqual([])
    await press('取消')
    await press('连接目标')
    expect(bodies('workspaces/connect')).toEqual([{ serverId: host.id }])
    await press('检查并恢复')
    expect(bodies('recover')).toEqual([{}])
    expect(screen.queryByText('放弃备份')).toBeNull()
  })
})

describe('预览、快速切换与方案', () => {
  it('recovers a transient state failure and previews the new profile without saving it twice', async () => {
    state.providers = [provider]
    respond['profiles/save'] = () => {
      state.profiles = [codex]
      loseRefresh(1)
      return { id: codex.id }
    }
    respond.preview = () => preview()
    await launch()
    await press('Codex 更多操作')
    await press('新建配置')
    change('配置名称', codex.name)
    change('模型 ID', codex.model)
    await press('保存配置')
    expect(button('确认切换').disabled).toBe(false)
    expect(bodies('profiles/save')).toHaveLength(1)
    expect(bodies('preview')).toEqual([{ serverId: localID, profileId: codex.id }])
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('dismisses a committed save and offers a read-only refresh if both state reads fail', async () => {
    state.providers = [provider]
    respond['profiles/save'] = () => {
      state.profiles = [codex]
      loseRefresh()
      return { id: codex.id }
    }
    await launch()
    await press('配置库')
    await press('新建配置')
    change('目标 Agent', 'codex')
    change('配置名称', codex.name)
    change('模型 ID', codex.model)
    await press('保存配置')
    expect(screen.getByRole('status').textContent).toBe('配置已保存')
    expect(screen.getByText(/无需重复提交/)).toBeTruthy()
    expect(screen.queryByRole('dialog')).toBeNull()
    await press('刷新状态')
    expect(screen.getByText(codex.name)).toBeTruthy()
    expect(bodies('profiles/save')).toHaveLength(1)
    expect(bodies('inspect')).toEqual([])
    expect(bodies('preview')).toEqual([])
  })

  it.each([false, true])(
    'never repeats a completed switch when a refresh is lost (quick=%s)',
    async (quickSafe) => {
      state.profiles = [codex]
      state.providers = [provider]
      respond.preview = () => preview([codex], { quickSafe })
      respond.switch = () => {
        state.workspace.agents.codex = { ...empty, exists: true, valid: true, profileId: codex.id }
        loseRefresh()
      }
      await launch()
      await press('配置库')
      await press('切换')
      if (!quickSafe) await press('确认切换')
      expect(screen.getByRole('status').textContent).toContain('已切换到')
      expect(screen.queryByRole('dialog')).toBeNull()
      await poll()
      expect(screen.getByText('使用中')).toBeTruthy()
      expect(bodies('switch')).toEqual([{ previewId: 'opaque-id' }])
      expect(bodies('preview')).toHaveLength(1)
    },
  )

  it('imports both Codex files, preserves bytes, and sends only the opaque preview ID when applying', async () => {
    const imported: Profile = {
      ...codex,
      id: 'new-id',
      mode: 'custom',
      providerId: '',
      model: '',
      hasConfig: true,
      hasAuthConfig: true,
    }
    respond['profiles/save'] = () => {
      state.profiles = [imported]
      return { id: imported.id }
    }
    respond.preview = () => preview([imported], { warnings: ['完整替换文件'] })
    await launch()
    await press('Codex 更多操作')
    await press('导入文件')
    expect(field('目标 Agent').value).toBe('codex')
    expect(bodies('profiles/read')).toEqual([])
    change('配置名称', imported.name)
    const config = '\ufeffmodel = "mine"\r\n'
    const bytes = new TextEncoder().encode(config)
    const authConfig = '{"token":"fixture-token"}'
    await act(async () => {
      fireEvent.change(field('导入 .codex/config.toml'), {
        target: { files: [{ size: bytes.length, arrayBuffer: async () => bytes.buffer }] },
      })
    })
    change('.codex/auth.json', authConfig)
    await press('保存配置')
    expect(bodies('profiles/save')[0]).toMatchObject({ agent: 'codex', mode: 'custom', config, authConfig })
    expect(bodies('preview')).toEqual([{ serverId: localID, profileId: imported.id }])
    expect(screen.getByText('完整替换文件')).toBeTruthy()
    expect(screen.queryByText(/fixture-token/)).toBeNull()
    expect(bodies('switch')).toEqual([])
    await press('确认切换')
    expect(bodies('switch')).toEqual([{ previewId: 'opaque-id' }])
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('prevents duplicate submissions and reports a changed-file conflict without retrying a write', async () => {
    state.profiles = [codex]
    state.providers = [provider]
    respond.preview = () => preview()
    await launch()
    await press('配置库')
    await press('切换')
    const confirm = button('确认切换')
    type Reply = Awaited<ReturnType<typeof native.request>>
    let finish!: (response: Reply) => void
    vi.mocked(native.request).mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finish = resolve
        }),
    )
    await press(confirm)
    expect(confirm.disabled).toBe(true)
    await press(confirm)
    await hotkey('r')
    await act(async () => {
      finish({ status: 409, data: { detail: '文件已更改，请重新预览。' } })
    })
    expect(screen.getByRole('alert').textContent).toContain('文件已更改')
    expect(bodies('switch')).toEqual([{ previewId: 'opaque-id' }])
    expect(bodies('inspect')).toEqual([])
    expect(screen.queryByText(/已切换到/)).toBeNull()
    expect(screen.queryByText('确认切换')).toBeNull()
    vi.mocked(native.request).mockResolvedValueOnce({ status: 409, data: { detail: '读取失败，请重试。' } })
    await press('重新预览')
    expect(screen.getByRole('alert').textContent).toContain('读取失败')
    respond.preview = () =>
      preview([codex], { previewId: 'fresh-id', quickSafe: true, warnings: ['最新文件已读取'] })
    await press('重新预览')
    expect(screen.getByText('最新文件已读取')).toBeTruthy()
    expect(bodies('preview')).toEqual(Array(3).fill({ serverId: localID, profileId: codex.id }))
    expect(bodies('switch')).toHaveLength(1)
    await press('确认切换')
    expect(bodies('switch')).toEqual([{ previewId: 'opaque-id' }, { previewId: 'fresh-id' }])
  })

  it('navigates across saved profiles and provider choices without taking over model input', async () => {
    state.profiles = [codex]
    state.providers = [provider]
    respond.preview = () => preview()
    await launch()
    await press('切换 Codex 配置')
    const search = field('搜索配置、路由组或供应商')
    expect(document.activeElement === search).toBe(true)
    fireEvent.keyDown(search, { key: 'ArrowUp' })
    const list = dialog('切换 Codex')
    expect(document.activeElement === list.getByText(provider.name).closest('button')).toBe(true)
    await press(document.activeElement!)
    const model = field('模型 ID')
    fireEvent.keyDown(model, { key: 'ArrowUp' })
    expect(document.activeElement === model).toBe(true)
    fireEvent.keyDown(model, { key: 'Enter' })
    fireEvent.keyDown(search, { key: 'Enter' })
    expect(bodies('preview')).toEqual([])
    change(search, codex.name)
    await act(async () => {
      fireEvent.keyDown(search, { key: 'Enter' })
    })
    expect(bodies('preview')).toEqual([{ serverId: localID, profileId: codex.id }])
    expect(bodies('switch')).toEqual([])
  })

  it('keeps the focused row, highlighted row and Enter target together after Tab and ArrowDown', async () => {
    state.profiles = [codex, claude]
    state.providers = [provider]
    state.routes = [route]
    respond.preview = () => preview([claude], { quickSafe: true })
    await launch()
    await hotkey('k')
    const list = dialog('快速切换')
    const first = list.getByText(codex.name).closest('button')!
    const second = list.getByText(claude.name).closest('button')!
    const scroll = vi.fn()
    second.scrollIntoView = scroll
    await act(async () => {
      first.focus()
    })
    fireEvent.keyDown(first, { key: 'ArrowDown' })
    expect(document.activeElement === second).toBe(true)
    expect(second.dataset.selected).toBe('true')
    expect(scroll).toHaveBeenCalledWith({ block: 'nearest' })
    fireEvent.keyDown(second, { key: 'Enter', isComposing: true })
    expect(bodies('preview')).toEqual([])
    await act(async () => {
      fireEvent.keyDown(second, { key: 'Enter' })
    })
    expect(bodies('preview')).toEqual([{ serverId: localID, profileId: claude.id }])
    expect(bodies('switch')).toHaveLength(1)
  })

  it('quick switches only on trusted previews and respects forced review and user preferences', async () => {
    state.profiles = [codex, claude]
    state.providers = [provider]
    state.routes = [route]
    respond.preview = () => preview([claude], { quickSafe: true })
    await launch()
    await hotkey('k')
    const search = field('搜索 Agent、模型、方案或配置')
    change(search, '开发配置')
    expect(screen.queryByText(claude.name)).toBeNull()
    change(search, '配置')
    // ArrowUp on the first match wraps around to the last saved profile.
    fireEvent.keyDown(search, { key: 'ArrowUp' })
    expect(document.activeElement === search).toBe(true)
    await act(async () => {
      fireEvent.keyDown(search, { key: 'Enter' })
    })
    expect(bodies('preview')).toEqual([{ serverId: localID, profileId: claude.id }])
    expect(bodies('switch')).toEqual([{ previewId: 'opaque-id' }])
    expect(screen.queryByRole('dialog')).toBeNull()
    await hotkey('2')
    await press('预览 ' + claude.name)
    expect(button('确认切换')).toBeTruthy()
    await press('取消')
    await hotkey(',')
    await press(field('本机快速切换'))
    await press('关闭')
    await hotkey('1')
    await press('切换 Claude Code 配置')
    await press(screen.getByText(claude.name))
    expect(button('确认切换')).toBeTruthy()
    expect(bodies('preview')).toHaveLength(3)
    expect(bodies('switch')).toHaveLength(1)
  })

  it('suggests only unchanged picks, then reviews a two-Agent scheme as one switch', async () => {
    state.profiles = [codex, claude]
    state.workspace.agents.codex = { ...empty, exists: true, valid: true, profileId: codex.id }
    state.workspace.agents.claude = {
      ...empty,
      exists: true,
      valid: true,
      profileId: claude.id,
      modified: true,
    }
    const preset = { id: 'scheme', name: '日常开发', picks: { codex: codex.id, claude: claude.id } }
    respond['presets/save'] = () => {
      state.presets = [preset]
    }
    respond.preview = () => preview([claude, codex], { name: preset.name })
    await launch()
    await press('保存当前方案')
    expect(field('Codex 的配置').value).toBe(codex.id)
    expect(field('Claude Code 的配置').value).toBe('')
    change('方案名称', preset.name)
    change('Claude Code 的配置', claude.id)
    await press('保存方案')
    expect(bodies('presets/save')).toEqual([{ name: preset.name, picks: preset.picks }])
    await press(screen.getByText(preset.name))
    expect(bodies('preview')).toEqual([{ serverId: localID, presetId: preset.id }])
    expect(screen.getByText('claude masked preview')).toBeTruthy()
    await press('~/.codex/config.toml')
    expect(screen.getByText('codex masked preview')).toBeTruthy()
    expect(bodies('switch')).toEqual([])
    await press('确认切换 2 个 Agent')
    expect(bodies('switch')).toEqual([{ previewId: 'opaque-id' }])
  })

  it('scopes history by immutable workspace ID and confirms the explicitly selected batch rollback', async () => {
    state.workspace = remote()
    state.servers = [host]
    const item = { ...historyItem, batchId: 'batch' }
    state.history = [
      item,
      {
        ...item,
        id: 'change-b',
        agent: 'claude',
        profileId: claude.id,
        profileName: claude.name,
        paths: ['.claude/settings.json'],
      },
      { ...item, id: 'other', serverId: 'unrelated', serverName: host.name, profileName: '其他主机配置' },
    ]
    await launch()
    await hotkey('6')
    expect(screen.queryByText(/其他主机配置/)).toBeNull()
    change('搜索 Agent 或配置', 'Codex')
    await press('撤销')
    expect(screen.queryByText('~/.claude/settings.json')).toBeNull()
    await press(screen.getByRole('checkbox', { name: /全部 2 个 Agent/ }))
    expect(screen.getByText('~/.claude/settings.json')).toBeTruthy()
    expect(bodies('rollback')).toEqual([])
    await press('确认撤销')
    expect(bodies('rollback')).toEqual([{ id: item.id, all: true }])
  })

  it('blocks a stale undo when the backup is no longer available', async () => {
    state.history = [{ ...historyItem, serverId: localID }]
    await launch()
    await press('撤销')
    state.history[0].canRollback = false
    await poll()
    expect(screen.getByRole('alert').textContent).toContain('切换记录已变化')
    expect(button('确认撤销').disabled).toBe(true)
    await press('确认撤销')
    expect(bodies('rollback')).toEqual([])
  })
})

describe('供应商与网关', () => {
  it('warns about SSH loopback in the direct model picker and disables a stale selection', async () => {
    state.servers = [host]
    state.workspace = remote()
    state.providers = [{ ...provider, baseUrl: 'http://127.0.0.1:1234/v1' }]
    await launch()
    await press('切换 Codex 配置')
    expect(document.activeElement).toBe(field('搜索配置、路由组或供应商'))
    await press(screen.getByText(provider.name))
    expect(document.activeElement).toBe(field('模型 ID'))
    expect(screen.getByText(/回环地址指向远端服务器/)).toBeTruthy()
    change('模型 ID', 'manual')
    await press(field('使用本机网关'))
    expect(screen.queryByText(/回环地址指向远端服务器/)).toBeNull()
    expect(button('预览并切换').disabled).toBe(false)
    state.workspace.online = false
    await poll()
    expect(button('预览并切换').disabled).toBe(true)
    expect(button('保存当前文件').disabled).toBe(true)
    expect(bodies('preview')).toEqual([])
  })

  it('discovers models on demand and previews protocol conversion without creating records on cancel', async () => {
    state.providers = [provider]
    respond['providers/models'] = () => ({ models: ['first', 'second'] })
    respond.preview = () => preview([claude], { created: true, createdRoute: true })
    await launch()
    await press('切换 Claude Code 配置')
    await press(screen.getByText(provider.name))
    expect(screen.getByText(/使用本机网关进行协议转换/)).toBeTruthy()
    expect(bodies('providers/models')).toEqual([])
    await press('获取模型')
    expect(bodies('providers/models')).toEqual([{ id: provider.id }])
    change('模型 ID 可用列表', 'second')
    expect(field('模型 ID').value).toBe('second')
    change('模型 ID', 'manual')
    await press('预览并切换')
    expect(bodies('preview')).toEqual([
      {
        serverId: localID,
        quick: { agent: 'claude', providerId: provider.id, model: 'manual', gateway: true },
      },
    ])
    expect(screen.getByText(/并创建一个单模型路由组/)).toBeTruthy()
    await press('取消')
    for (const path of ['switch', 'profiles/save', 'routes/save', 'keys/create'])
      expect(bodies(path)).toEqual([])
  })

  it('keeps the profile draft through nested provider and route creation in the library', async () => {
    respond['providers/save'] = () => {
      state.providers = [provider]
    }
    respond['routes/save'] = () => {
      state.routes = [route]
    }
    await launch()
    await press('配置库')
    await press('新建配置')
    change('配置名称', '网关配置')
    change('目标 Agent', 'codex')
    await press('网关路由')
    change('推理强度', 'high')
    await press('创建路由组')
    change('模型别名', route.name)
    await press('添加供应商')
    change('供应商名称', provider.name)
    change(screen.getByLabelText(/API 基础地址/), provider.baseUrl)
    change(screen.getByPlaceholderText('输入 API 密钥'), 'demo-credential')
    await press('保存供应商')
    change('供应商 1', provider.id)
    change('模型 1', 'fast')
    await press('保存路由组')
    expect(bodies('routes/save')).toEqual([
      { name: route.name, strategy: 'priority', targets: route.targets },
    ])
    expect(field('配置名称').value).toBe('网关配置')
    expect(field('路由组').value).toBe(route.id)
    await press('保存配置')
    expect(bodies('profiles/save')[0]).toMatchObject({
      mode: 'gateway',
      agent: 'codex',
      routeId: route.id,
      effort: 'high',
    })
    expect(bodies('preview')).toEqual([])
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('shows a route-scoped token once, keeps it out of storage and confirms revocation', async () => {
    state.routes = [route]
    const key = { id: 'key-a', label: '编辑器', routeId: route.id, created: '2026-01-23T08:00:00Z' }
    const token = 'one-time-fixture'
    respond['keys/create'] = () => {
      state.keys = [key]
      loseRefresh()
      return { token }
    }
    respond['keys/delete'] = () => {
      state.keys = []
    }
    await launch()
    await press('网关')
    expect(screen.getByText('http://127.0.0.1:17431', { selector: '.panel-head code' })).toBeTruthy()
    await press('创建网关密钥')
    change('密钥名称', key.label)
    expect(button('创建密钥').disabled).toBe(true)
    change('路由权限', '*')
    expect(screen.getByText(/所有当前和未来的路由组/)).toBeTruthy()
    change('路由权限', key.routeId)
    await press('创建密钥')
    expect(bodies('keys/create')).toEqual([{ label: key.label, routeId: key.routeId }])
    expect(screen.getByText(token)).toBeTruthy()
    expect(JSON.stringify([localStorage, sessionStorage])).not.toContain(token)
    await press('我已保存')
    expect(screen.queryByText(token)).toBeNull()
    expect(screen.getByText('网关密钥已创建')).toBeTruthy()
    await press('刷新状态')
    expect(bodies('keys/create')).toHaveLength(1)
    await press('撤销 ' + key.label)
    expect(bodies('keys/delete')).toEqual([])
    await press('确认撤销')
    expect(bodies('keys/delete')).toEqual([{ id: key.id }])
    expect(screen.queryByText(key.label)).toBeNull()
  })

  it('retries the native gateway and keeps tunnel shutdown behind confirmation', async () => {
    state.gatewayOnline = false
    state.servers = [{ ...host, tunnel: 'online' }]
    vi.mocked(native.retryGateway).mockImplementation(async () => {
      state.gatewayOnline = true
      return true
    })
    await launch()
    expect(screen.getByText(/网关端口 17431 不可用/)).toBeTruthy()
    await press('重试')
    expect(native.retryGateway).toHaveBeenCalledOnce()
    expect(screen.queryByText(/网关端口 17431 不可用/)).toBeNull()
    await hotkey('5')
    await press('关闭隧道')
    expect(bodies('servers/tunnel')).toEqual([])
    await press(dialog('关闭反向隧道').getByText('关闭隧道', { selector: 'button' }))
    expect(bodies('servers/tunnel')).toEqual([{ id: host.id, enabled: false }])
  })
})

describe('Agent 接管与恢复原配置', () => {
  const codexSwitch = (checked: boolean) => screen.getByRole('switch', { name: 'Codex 接管', checked })
  const gateway: Profile = {
    ...codex,
    id: 'gateway-code',
    mode: 'gateway',
    providerId: '',
    model: '',
    routeId: route.id,
  }

  function managed(profile = codex) {
    const w = state.workspace
    state.profiles = [profile]
    state.providers = [provider]
    state.routes = [route]
    w.agents.codex = {
      ...empty,
      exists: true,
      valid: true,
      profileId: profile.id,
      model: profile.model || route.name,
    }
    if (!w.local) state.servers = [{ ...host, connected: w.online, active: { codex: profile.id } }]
    state.history = [{ ...historyItem, serverId: w.id, serverName: w.name, profileId: profile.id }]
    let count = 0
    // Even a mistakenly trusted preview must never make restore automatic.
    respond.preview = () => ({
      ...preview([profile], {
        previewId: 'restore-' + ++count,
        quickSafe: true,
        files: [
          {
            agent: 'codex',
            path: agentInfo.codex.path,
            before: 'managed file',
            after: 'original file',
            changed: true,
          },
        ],
      }),
      restoreCount: 3,
    })
    respond.switch = () => {
      w.agents.codex = { ...empty, exists: true, valid: true, model: 'before-relay' }
      state.history = [{ ...state.history[0], id: 'restored', action: 'restore', canRollback: false }]
    }
  }

  it('opens the matching picker without writing when an unmanaged Agent is toggled', async () => {
    state.profiles = [codex]
    state.providers = [provider]
    await launch()
    expect(screen.getAllByRole('switch')).toHaveLength(4)
    for (const { name } of Object.values(agentInfo)) {
      expect(screen.getByRole('switch', { name: name + ' 接管', checked: false })).toBeTruthy()
    }
    vi.mocked(native.request).mockClear()
    await press(codexSwitch(false))
    expect(dialog('切换 Codex').getByText(codex.name)).toBeTruthy()
    await press('关闭')
    expect(codexSwitch(false)).toBeTruthy()
    expect(vi.mocked(native.request).mock.calls.every(([path]) => path === 'state')).toBe(true)
    await press('配置库')
    expect(screen.queryByRole('switch')).toBeNull()
  })

  it.each([codex, gateway])(
    'requires a fresh confirmed restore after cancelling a $mode takeover preview',
    async (profile) => {
      managed(profile)
      await launch()
      await press(codexSwitch(true))
      const restore = dialog('退出 Codex 接管')
      expect(restore.getByText('original file')).toBeTruthy()
      expect(bodies('preview')).toEqual([{ serverId: localID, restoreAgent: 'codex' }])
      expect(bodies('switch')).toEqual([])
      await press('取消')
      expect(screen.queryByRole('dialog')).toBeNull()
      expect(bodies('switch')).toEqual([])
      expect(bodies('rollback')).toEqual([])
      await press(codexSwitch(true))
      expect(bodies('preview')).toEqual(Array(2).fill({ serverId: localID, restoreAgent: 'codex' }))
      expect(bodies('switch')).toEqual([])
      await press('确认恢复')
      expect(bodies('switch')).toEqual([{ previewId: 'restore-2' }])
      expect(bodies('rollback')).toEqual([])
      expect(codexSwitch(false)).toBeTruthy()
      expect(screen.getByText('before-relay')).toBeTruthy()
      expect(within(screen.getByRole('main')).getByText('恢复原配置')).toBeTruthy()
      await press('记录')
      expect(screen.getByText('恢复原配置')).toBeTruthy()
      expect(screen.queryByRole('button', { name: '撤销' })).toBeNull()
    },
  )

  it('binds restore to the active SSH host and disables all takeover toggles on disconnect', async () => {
    state.workspace = remote()
    managed(gateway)
    await launch()
    await press(codexSwitch(true))
    expect(bodies('preview')).toEqual([{ serverId: host.id, restoreAgent: 'codex' }])
    expect(button('确认恢复').disabled).toBe(false)
    state.workspace.online = false
    await poll()
    expect(button('确认恢复').disabled).toBe(true)
    await press('确认恢复')
    await press('取消')
    for (const toggle of screen.getAllByRole('switch')) expect(toggle.matches(':disabled')).toBe(true)
    await press(codexSwitch(true))
    expect(bodies('preview')).toHaveLength(1)
    expect(bodies('switch')).toEqual([])
    expect(bodies('workspaces/local')).toEqual([])
  })

  it('shows external edits but leaves the safety check to the backend and never writes a rejected restore', async () => {
    managed()
    state.workspace.agents.codex!.modified = true
    await launch()
    expect(screen.getByText(/外部更改|外部修改/)).toBeTruthy()
    vi.mocked(native.request).mockResolvedValueOnce({
      status: 409,
      data: { detail: '文件与备份不符，无法安全恢复。' },
    })
    await press(codexSwitch(true))
    expect(bodies('preview')).toEqual([{ serverId: localID, restoreAgent: 'codex' }])
    expect(screen.getByRole('alert').textContent).toContain('文件与备份不符')
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(codexSwitch(true)).toBeTruthy()
    expect(bodies('switch')).toEqual([])
    expect(bodies('rollback')).toEqual([])
  })

  it('requests another restore preview after a conflict and uses only its new ID on confirmation', async () => {
    state.workspace = remote()
    managed()
    await launch()
    await press(codexSwitch(true))
    vi.mocked(native.request).mockResolvedValueOnce({ status: 409, data: { detail: '预览已过期。' } })
    await press('确认恢复')
    await press('重新预览')
    expect(bodies('preview')).toEqual(Array(2).fill({ serverId: host.id, restoreAgent: 'codex' }))
    expect(bodies('switch')).toEqual([{ previewId: 'restore-1' }])
    await press('确认恢复')
    expect(bodies('switch')).toEqual([{ previewId: 'restore-1' }, { previewId: 'restore-2' }])
    expect(bodies('workspaces/local')).toEqual([])
    expect(codexSwitch(false)).toBeTruthy()
  })
})
