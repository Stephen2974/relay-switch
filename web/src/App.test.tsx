// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { App } from './App'
import { request, type State, type Server, type Profile } from './api'

// Full-workspace flows exercise multiple nested dialogs in jsdom and may run
// alongside the Go builds on a resource-constrained runner.
vi.setConfig({testTimeout: 30000})

const sampleServer: Server = {
  id: 'server-a', name: '研发机', host: 'host.local', port: 22, username: 'dev', auth: 'agent', keyPath: '',
  fingerprint: 'SHA256:' + 'x'.repeat(43), tunnelPort: 17431, tunnel: 'off', hasPassword: false, hasPassphrase: false, connected: true, active: {},
}
const sampleProfile: Profile = {
  id: 'profile-a', name: '开发配置', agent: 'codex', mode: 'custom', providerId: '', model: '', routeId: '',
  hasConfig: true, hasAuthConfig: false,
}
let state: State
let requests: { path: string, data?: Record<string, unknown>, headers: Headers }[]
let respond: (path: string, data: Record<string, unknown>) => unknown

function reply(data: unknown, status = 200) {
  return new Response(JSON.stringify(data), {status, headers: {'Content-Type': 'application/json'}})
}
function change(element: Element, value: string) {
  fireEvent.change(element, { target: {value} })
}
function press(label: string) {
  const textButton = screen.queryByText(label, {selector: 'button'})
  fireEvent.click(textButton ?? screen.getByRole('button', {name: label}))
}

beforeEach(() => {
  state = {
    initialized: true, unlocked: true, gatewayPort: 17432, keys: [], pending: null,
    servers: [], providers: [], profiles: [], routes: [], history: [],
    stats: {requests: 0, failures: 0, active: 0, events: [], inputTokens: 0, outputTokens: 0, cooldowns: []},
  }
  requests = []
  respond = () => ({ok: true})
  vi.stubGlobal('scrollTo', () => {})
  vi.stubGlobal('fetch', vi.fn(async (url: string, init: RequestInit) => {
    const path = url.substring('/api/'.length)
    const headers = new Headers(init.headers)
    const data = init.body && JSON.parse(String(init.body))
    requests.push({path, data, headers})
    if (path === 'state') return reply(state)
    const result = respond(path, data)
    return result instanceof Response ? result : reply(result)
  }))
})
afterEach(() => {
  cleanup()
  sessionStorage.clear()
  vi.unstubAllGlobals()
})

describe('本地会话', () => {
  it('requires a matching password, establishes a tab-bound session, then clears it on lock', async () => {
    state.initialized = state.unlocked = false
    respond = path => {
      if (path === 'unlock') {
        state.initialized = state.unlocked = true
        return {session: 'tab-session'}
      }
      if (path === 'lock') state.unlocked = false
      return {ok: true}
    }
    render(<App />)
    change(await screen.findByPlaceholderText('至少 8 个字符'), 'example-1')
    change(screen.getByPlaceholderText('再次输入主密码'), 'example-2')
    press('创建并进入')
    expect(await screen.findByRole('alert')).toBeTruthy()
    expect(requests.map(r => r.path)).not.toContain('unlock')
    change(screen.getByPlaceholderText('再次输入主密码'), 'example-1')
    press('创建并进入')
    await screen.findByRole('heading', {name: '远程部署'})
    expect(requests.find(r => r.path === 'unlock')!.headers.get('X-Relay')).toBe('1')
    expect(requests.at(-1)!.headers.get('X-Relay-Session')).toBe('tab-session')
    expect(sessionStorage.getItem('relay-session')).toBe('tab-session')
    press('锁定保险库')
    fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', {name: '锁定保险库'}))
    await screen.findByRole('heading', {name: '解锁保险库'})
    expect(sessionStorage.getItem('relay-session')).toBeNull()
  })

  it('masks submitted secrets in server error responses', async () => {
    respond = () => reply({detail: 'invalid secret-123'}, 400)
    await expect(request('providers/save', {apiKey: 'secret-123'})).rejects.toThrow('invalid ••••••')
  })
})

describe('SSH 与部署', () => {
  it('probes only the host and port, invalidates confirmation on host change, then saves a pin', async () => {
    respond = path => {
      if (path === 'servers/probe') return {fingerprint: sampleServer.fingerprint}
      if (path === 'servers/save') {
        // A second session saved another host just before this one.
        state.servers.push({...sampleServer, id: 'other', name: '另一台主机'}, sampleServer)
        return {ok: true, id: sampleServer.id}
      }
      return {ok: true}
    }
    render(<App />)
    await screen.findByText('添加第一台服务器')
    press('添加服务器')
    const dialog = within(screen.getByRole('dialog'))
    change(dialog.getByLabelText('服务器名称'), sampleServer.name)
    change(dialog.getByLabelText('SSH 用户名'), sampleServer.username)
    change(dialog.getByLabelText('主机地址'), 'original.local')
    press('读取指纹')
    await dialog.findByText(sampleServer.fingerprint)
    expect(requests.find(r => r.path === 'servers/probe')?.data).toEqual({host: 'original.local', port: 22})
    const submit = dialog.getByRole('button', {name: '添加服务器'}) as HTMLButtonElement
    expect(submit.disabled).toBe(true)
    fireEvent.click(dialog.getByRole('checkbox'))
    expect(submit.disabled).toBe(false)
    change(dialog.getByLabelText('主机地址'), sampleServer.host)
    expect(submit.disabled).toBe(true)
    press('读取指纹')
    await dialog.findByText(sampleServer.fingerprint)
    fireEvent.click(dialog.getByRole('checkbox'))
    fireEvent.click(submit)
    await screen.findByText(sampleServer.name)
    expect(requests.find(r => r.path === 'servers/save')?.data).toMatchObject({
      fingerprint: sampleServer.fingerprint, auth: 'agent', host: 'host.local', port: 22, username: 'dev',
    })
  })

  it('imports a custom profile and submits only the opaque preview ID after confirmation', async () => {
    state.servers.push(sampleServer)
    respond = path => {
      if (path === 'profiles/save') state.profiles.push(sampleProfile)
      if (path === 'preview') return {
        previewId: 'preview-1', warnings: ['请核对内容'],
        files: [{path: '.codex/config.toml', before: null, after: 'model = "example"', changed: true}],
      }
      if (path === 'deploy') state.history.push({
        id: 'backup-a', profileId: sampleProfile.id, serverId: sampleServer.id, profileName: sampleProfile.name,
        serverName: sampleServer.name, agent: 'codex', time: new Date().toISOString(), paths: ['.codex/config.toml'], action: 'deploy', canRollback: true,
      })
      if (path === 'rollback') state.history[0].canRollback = false
      return {ok: true}
    }
    render(<App />)
    await screen.findByText('研发机')
    press('新建配置文件')
    change(screen.getByLabelText('配置名称'), sampleProfile.name)
    change(screen.getByLabelText('目标 Agent'), 'codex')
    change(screen.getByLabelText('.codex/config.toml'), 'model = "example"')
    press('保存配置')
    await screen.findByText(sampleProfile.name)
    expect(requests.find(r => r.path === 'profiles/save')?.data).toMatchObject({agent: 'codex', mode: 'custom', config: 'model = "example"'})
    press('预览变更')
    await screen.findByText('请核对内容')
    expect(requests.find(r => r.path === 'preview')?.data).toEqual({serverId: 'server-a', profileId: 'profile-a'})
    expect((screen.getByRole('button', {name: '确认部署'}) as HTMLButtonElement).disabled).toBe(true)
    fireEvent.click(screen.getByRole('checkbox'))
    press('确认部署')
    await screen.findByRole('button', {name: '回滚'})
    expect(requests.find(r => r.path === 'deploy')?.data).toEqual({previewId: 'preview-1'})
    press('回滚')
    press('确认回滚')
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(requests.find(r => r.path === 'rollback')?.data).toEqual({id: 'backup-a'})
  })

  it('allows updating credentials while preserving recovery identity and requiring discard confirmation', async () => {
    state.servers = [{...sampleServer, id: 'other', host: 'other.local'}, {...sampleServer, name: '重命名后的主机'}]
    state.pending = {serverId: sampleServer.id, serverName: sampleServer.name, profileName: sampleProfile.name, paths: ['.codex/config.toml'], agent: 'codex'}
    render(<App />)
    await screen.findByText('更新 SSH 凭据')
    expect(screen.getByText(/检测到中断的部署 · 重命名后的主机/)).toBeTruthy()
    press('测试连接')
    await screen.findByText('SSH 与 SFTP 连接正常')
    expect(requests.find(r => r.path === 'servers/check')?.data).toEqual({id: sampleServer.id})
    press('更新 SSH 凭据')
    expect((screen.getByLabelText('主机地址') as HTMLInputElement).readOnly).toBe(true)
    expect((screen.getByLabelText('主机地址') as HTMLInputElement).value).toBe('host.local')
    expect((screen.getByLabelText('SSH 用户名') as HTMLInputElement).readOnly).toBe(true)
    press('取消')
    press('放弃记录')
    expect(requests.find(r => r.path === 'recover')).toBeUndefined()
    press('确认放弃')
    await waitFor(() => expect(requests.find(r => r.path === 'recover')?.data).toEqual({discard: true}))
  })

  it('resolves rollback by immutable server ID when a historical name has been reused', async () => {
    state.servers = [{...sampleServer, id: 'other', host: 'other.local'}, {...sampleServer, name: '重命名后的主机'}]
    state.history = [{
      id: 'backup-a', profileId: sampleProfile.id, serverId: sampleServer.id, profileName: sampleProfile.name,
      serverName: sampleServer.name, agent: 'codex', time: new Date().toISOString(), paths: ['.codex/config.toml'], action: 'deploy', canRollback: true,
    }]
    render(<App />)
    await screen.findByText('回滚')
    press('回滚')
    const dialog = within(screen.getByRole('dialog'))
    expect(dialog.getByText('重命名后的主机')).toBeTruthy()
    expect(dialog.getByText('dev@host.local:22')).toBeTruthy()
    expect(dialog.queryByText('dev@other.local:22')).toBeNull()
    expect(dialog.getByText(/部署时此服务器名为/)).toBeTruthy()
  })

  it('keeps imported bytes and warns about overlay credentials when switching to gateway mode', async () => {
    render(<App />)
    await screen.findByText('准备 Agent 配置')
    press('新建配置文件')
    change(screen.getByLabelText('配置名称'), '本地导入')
    const source = '\uFEFF{"env":{"OTHER_TOKEN":"sensitive"}}\r\n'
    const bytes = new TextEncoder().encode(source)
    fireEvent.change(screen.getByLabelText('导入 .claude/settings.json'), {
      target:{files:[{size:bytes.byteLength, arrayBuffer: async () => bytes.buffer}]},
    })
    await waitFor(() => expect((screen.getByLabelText('.claude/settings.json') as HTMLTextAreaElement).value).toContain('OTHER_TOKEN'))
    press('网关路由')
    expect(screen.getByText(/额外配置也会写入远端/)).toBeTruthy()
    press('自定义文件')
    press('保存配置')
    await waitFor(() => expect(requests.find(r => r.path === 'profiles/save')?.data?.config).toBe(source))
  })
})

describe('网关路由', () => {
  it('switches editable presets without carrying over credentials', async () => {
    render(<App />)
    await screen.findByText('准备 Agent 配置')
    fireEvent.click(screen.getByRole('button', {name:/^供应商\s*0$/}))
    press('添加供应商')
    const presets = screen.getByLabelText('供应商预设')
    change(presets, 'Ollama')
    expect((screen.getByLabelText(/API 基础地址/) as HTMLInputElement).value).toBe('http://127.0.0.1:11434/v1')
    expect((screen.getByPlaceholderText('输入 API 密钥') as HTMLInputElement).value).toBe('ollama')
    change(presets, 'DeepSeek')
    expect((screen.getByPlaceholderText('输入 API 密钥') as HTMLInputElement).value).toBe('')
    expect((screen.getByLabelText(/API 基础地址/) as HTMLInputElement).value).toBe('https://api.deepseek.com/v1')
    change(screen.getByLabelText('供应商名称'), '我的 API')
    change(screen.getByPlaceholderText('输入 API 密钥'), 'temporary')
    press('保存供应商')
    await waitFor(() => expect(requests.find(r => r.path === 'providers/save')?.data).toMatchObject({
      name: '我的 API', apiKey: 'temporary', protocol: 'chat', baseUrl: 'https://api.deepseek.com/v1',
    }))
  })

  it('discovers models only on demand and allows manual overrides', async () => {
    state.providers = [{ id: 'p', name: '本机服务', protocol: 'chat', baseUrl: 'http://127.0.0.1:11434/v1', hasKey: true }]
    respond = path => path === 'providers/models' ? {models: ['small', 'big']} : {ok: true}
    render(<App />)
    await screen.findByText('准备 Agent 配置')
    press('新建配置文件')
    change(screen.getByLabelText('配置名称'), '本机测试')
    change(screen.getByLabelText('目标 Agent'), 'opencode')
    press('直连供应商')
    expect(screen.getByText(/直连时回环地址指向远端服务器/)).toBeTruthy()
    expect(requests.find(r => r.path === 'providers/models')).toBeUndefined()
    press('获取模型')
    change(await screen.findByLabelText('模型 ID 可用列表'), 'big')
    expect(requests.find(r => r.path === 'providers/models')?.data).toEqual({id:'p'})
    expect((screen.getByLabelText('模型 ID') as HTMLInputElement).value).toBe('big')
    change(screen.getByLabelText('模型 ID'), 'manual')
    press('保存配置')
    await waitFor(() => expect(requests.find(r => r.path === 'profiles/save')?.data).toMatchObject({model:'manual'}))
  })

  it('preserves the profile draft through nested route and provider setup', async () => {
    respond = (path, data) => {
      if (path === 'providers/models') return { models: ['demo'] }
      if (path === 'providers/save') state.providers.push({
        id: 'provider-a', name: '上游服务', baseUrl: 'https://upstream.example', protocol: 'openai', hasKey: true,
      })
      if (path === 'routes/save') state.routes.push({
        id: 'route-a', name: String(data.name), strategy: 'priority', targets: [{providerId: 'provider-a', model: 'demo'}],
      })
      return {ok: true}
    }
    render(<App />)
    await screen.findByText('准备 Agent 配置')
    press('新建配置文件')
    change(screen.getByLabelText('配置名称'), '网关配置')
    change(screen.getByLabelText('目标 Agent'), 'codex')
    press('网关路由')
    press('创建路由组')
    change(screen.getByLabelText(/模型别名/), 'coding')
    press('添加供应商')
    change(screen.getByLabelText('供应商名称'), '上游服务')
    change(screen.getByLabelText(/API 基础地址/), 'https://upstream.example')
    change(screen.getByPlaceholderText('输入 API 密钥'), 'demo-credential')
    press('保存供应商')
    await screen.findByLabelText('供应商 1')
    change(screen.getByLabelText('供应商 1'), 'provider-a')
    press('获取模型')
    change(await screen.findByLabelText('模型 1 可用列表'), 'demo')
    press('保存路由组')
    await waitFor(() => expect(screen.getAllByRole('dialog').length).toBe(1))
    expect((screen.getByLabelText('配置名称') as HTMLInputElement).value).toBe('网关配置')
    expect((screen.getByLabelText('路由组') as HTMLSelectElement).value).toBe('route-a')
    press('保存配置')
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(requests.find(r => r.path === 'profiles/save')?.data).toMatchObject({
      mode: 'gateway', agent: 'codex', routeId: 'route-a', authConfig: '', model: '', providerId: '',
    })
  })

  it('keeps standalone gateway tokens out of session storage and requires confirmation to revoke them', async () => {
    state.routes = [{id: 'route-a', name: 'coding', strategy: 'priority', targets: []}]
    respond = path => {
      if (path === 'keys/create') {
        state.keys = [{id: 'key-a', label: '编辑器', routeId: 'route-a', created: new Date().toISOString()}]
        return {token: 'one-time-credential'}
      }
      if (path === 'keys/delete') state.keys = []
      return {ok: true}
    }
    render(<App />)
    await screen.findByText('准备 Agent 配置')
    press('本地网关')
    press('创建网关密钥')
    change(screen.getByLabelText('密钥名称'), '编辑器')
    change(screen.getByLabelText('路由权限'), 'route-a')
    press('创建密钥')
    await screen.findByText('one-time-credential')
    expect(sessionStorage.length).toBe(0)
    press('我已保存')
    expect(screen.queryByText('one-time-credential')).toBeNull()
    press('撤销 编辑器')
    expect(requests.find(r => r.path === 'keys/delete')).toBeUndefined()
    press('确认撤销')
    await waitFor(() => expect(requests.find(r => r.path === 'keys/delete')?.data).toEqual({id: 'key-a'}))
  })
})
