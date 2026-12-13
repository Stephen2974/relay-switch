// @vitest-environment jsdom
import type { ReactNode } from 'react'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { request, type Profile, type Provider, type Route } from './api'
import { SessionContext, type Session } from './context'
import { ProfileEditor } from './ProfileEditor'
import { ProviderEditor, RouteEditor } from './RoutingEditors'

vi.mock('./native', () => ({ native: { request: vi.fn() } }))
vi.mock('./api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('./api')>()),
  request: vi.fn(),
}))

const providers: Provider[] = [
  { id: 'a', name: 'A', protocol: 'openai', baseUrl: 'https://a.example', hasKey: true },
  { id: 'b', name: 'B', protocol: 'anthropic', baseUrl: 'https://b.example', hasKey: true },
  { id: 'c', name: 'C', protocol: 'chat', baseUrl: 'http://127.0.0.1:11434/v1', hasKey: true },
  { id: 'd', name: 'D', protocol: 'gemini', baseUrl: 'https://d.example', hasKey: true },
]
const route: Route = {
  id: 'r',
  name: 'coding',
  strategy: 'priority',
  targets: [
    { providerId: 'a', model: 'first' },
    { providerId: 'b', model: 'second' },
  ],
}
const profile: Profile = {
  id: 'p',
  name: '自带配置',
  agent: 'codex',
  mode: 'custom',
  providerId: '',
  routeId: '',
  model: '',
  hasConfig: true,
  hasAuthConfig: true,
}
const mutate = vi.fn()
function editor(node: ReactNode, remote = false) {
  const session = {
    state: { profiles: [profile], routes: [route], providers },
    selectedServer: remote ? { id: 'ssh', name: '测试主机' } : undefined,
    busy: '',
    error: '',
    open: vi.fn(),
    close: vi.fn(),
    mutate,
    run: async (_label: string, fn: () => Promise<void>) => fn(),
    selectProfile: vi.fn(),
  } as unknown as Session
  return render(<SessionContext.Provider value={session}>{node}</SessionContext.Provider>)
}

const field = (label: string) => screen.getByLabelText(label) as HTMLInputElement
const change = (label: string, value: string) => fireEvent.change(field(label), { target: { value } })
const click = (text: string) => fireEvent.click(screen.getByText(text, { selector: 'button' }))

function beginImport(path: string) {
  let finish!: (bytes: ArrayBuffer) => void
  const file = {
    size: 128,
    arrayBuffer: () =>
      new Promise<ArrayBuffer>((resolve) => {
        finish = resolve
      }),
  }
  fireEvent.drop(field(path), { dataTransfer: { types: ['Files'], files: [file] } })
  return async (value: string) => {
    await act(async () => {
      finish(new TextEncoder().encode(value).buffer)
    })
  }
}

beforeEach(() => {
  vi.resetAllMocks()
})
afterEach(cleanup)

describe('配置编辑器', () => {
  it('prefills a direct Codex configuration and leaves discovery opt-in', async () => {
    vi.mocked(request).mockResolvedValue({ models: ['found', 'found'] })
    editor(<ProfileEditor agent="codex" providerId="a" model="prefilled" />)
    expect(field('目标 Agent').value).toBe('codex')
    expect(field('模型 ID').value).toBe('prefilled')
    expect(request).not.toHaveBeenCalled()
    change('配置名称', '日常')
    click('获取模型')
    await screen.findByLabelText('模型 ID 可用列表')
    expect(request).toHaveBeenCalledWith('providers/models', { id: 'a' })
    expect(field('模型 ID').value).toBe('prefilled')
    change('模型 ID 可用列表', 'found')
    change('推理强度', 'max')
    expect(screen.getByText(/客户端同时支持/)).toBeTruthy()
    click('保存配置')
    expect(mutate.mock.calls[0][1]).toMatchObject({
      mode: 'direct',
      providerId: 'a',
      model: 'found',
      effort: 'max',
    })
  })

  it('writes Claude tiers only for direct mode and preserves the draft across tabs', () => {
    editor(<ProfileEditor agent="claude" model="primary" />)
    change('配置名称', '分档')
    fireEvent.click(screen.getByText('分档模型'))
    change('Haiku', 'fast')
    change('Opus', 'powerful')
    click('网关路由')
    expect(screen.queryByLabelText('Opus')).toBeNull()
    click('保存配置')
    expect(mutate.mock.calls[0][1]).toMatchObject({ mode: 'gateway', routeId: 'r', haiku: '', opus: '' })
    click('直连供应商')
    click('保存配置')
    expect(mutate.mock.calls[1][1]).toMatchObject({
      mode: 'direct',
      haiku: 'fast',
      sonnet: '',
      opus: 'powerful',
    })
  })

  it('recognizes a preselected gateway route and supports Codex effort there', () => {
    editor(<ProfileEditor agent="codex" routeId="r" />)
    expect(field('路由组').value).toBe('r')
    expect(screen.queryByText(/SSH 反向隧道/)).toBeNull()
    change('配置名称', '路由')
    change('推理强度', 'ultra')
    click('保存配置')
    expect(mutate.mock.calls[0][1]).toMatchObject({
      mode: 'gateway',
      routeId: 'r',
      effort: 'ultra',
      providerId: '',
      model: '',
    })
  })

  it('requires the original vault contents for a copy without implicitly exposing credentials', async () => {
    const raw = { config: 'model = "mine"\r\n', authConfig: '{"token":"demo-value"}' }
    vi.mocked(request).mockResolvedValue(raw)
    editor(<ProfileEditor item={profile} duplicate />)
    expect(request).toHaveBeenCalledWith('profiles/read', { id: 'p' })
    const button = screen.getByText('保存副本') as HTMLButtonElement
    await waitFor(() => expect(button.disabled).toBe(false))
    expect(document.body.textContent).not.toContain('demo-value')
    click('保存副本')
    expect(mutate.mock.calls[0][1]).toMatchObject({ ...raw, name: '自带配置 副本' })
    expect(mutate.mock.calls[0][1]).not.toHaveProperty('id')
  })

  it('cannot accidentally save an empty copy if the vault read fails', async () => {
    vi.mocked(request).mockRejectedValue(new Error('secret text'))
    editor(<ProfileEditor item={profile} duplicate />)
    await screen.findByText('重试')
    expect(document.body.textContent).not.toContain('secret text')
    expect((screen.getByText('保存副本') as HTMLButtonElement).disabled).toBe(true)
    expect(mutate).not.toHaveBeenCalled()
  })

  it('preserves exact imported text, including a BOM, without reading local files on mount', async () => {
    editor(<ProfileEditor agent="claude" mode="custom" />)
    expect(request).not.toHaveBeenCalled()
    change('配置名称', '已有文件')
    const source = '\uFEFF{"env":{"OTHER_TOKEN":"sensitive"}}\r\n'
    const bytes = new TextEncoder().encode(source)
    fireEvent.change(field('导入 .claude/settings.json'), {
      target: { files: [{ size: bytes.byteLength, arrayBuffer: async () => bytes.buffer }] },
    })
    await waitFor(() => expect(field('.claude/settings.json').value).toContain('OTHER_TOKEN'))
    click('网关路由')
    expect(screen.getByText(/额外配置也会写入本机/)).toBeTruthy()
    click('自定义文件')
    click('保存配置')
    expect(mutate.mock.calls[0][1].config).toBe(source)
  })

  it('allows importing only Gemini settings without overwriting an existing .env', () => {
    editor(<ProfileEditor agent="gemini" mode="custom" />)
    change('配置名称', '偏好设置')
    change('.gemini/settings.json', '{"ui":{"theme":"Default"}}')
    expect(field('.gemini/.env').required).toBe(false)
    click('保存配置')
    expect(mutate.mock.calls[0][1]).toMatchObject({
      agent: 'gemini',
      config: '',
      authConfig: '{"ui":{"theme":"Default"}}',
    })
  })

  it('blocks both button and form submission until the main and login files finish reading', async () => {
    editor(<ProfileEditor agent="codex" mode="custom" />)
    change('配置名称', '同步导入')
    change('.codex/config.toml', 'model = "old"')
    change('.codex/auth.json', '{"key":"old"}')
    const save = screen.getByText('保存配置') as HTMLButtonElement
    const finishAuth = beginImport('.codex/auth.json')
    const finishConfig = beginImport('.codex/config.toml')
    expect(save.disabled).toBe(true)
    expect(field('目标 Agent').disabled).toBe(true)
    await finishConfig('model = "new"')
    expect(save.disabled).toBe(true)
    click('直连供应商')
    fireEvent.submit(save.form!)
    expect(mutate).not.toHaveBeenCalled()
    await finishAuth('{"key":"new"}')
    expect(save.disabled).toBe(false)
    click('保存配置')
    expect(mutate.mock.calls[0][1]).toMatchObject({
      mode: 'custom',
      config: 'model = "new"',
      authConfig: '{"key":"new"}',
    })
  })

  it('requires explicit confirmation before keeping a previous login file after a failed import', async () => {
    editor(<ProfileEditor agent="codex" mode="custom" />)
    change('配置名称', '替换登录文件')
    change('.codex/config.toml', 'model = "new"')
    change('.codex/auth.json', '{"key":"previous"}')
    fireEvent.change(field('导入 .codex/auth.json'), { target: { files: [{ size: 256 * 1024 + 1 }] } })
    expect(screen.getByRole('alert').textContent).toContain('256 KiB')
    click('保存配置')
    expect(mutate).not.toHaveBeenCalled()
    click('保留原内容')
    click('保存配置')
    expect(mutate.mock.calls[0][1].authConfig).toBe('{"key":"previous"}')
  })

  it('ignores late imports and unblocks after correcting invalid file contents', async () => {
    editor(<ProfileEditor agent="claude" mode="custom" />)
    change('配置名称', '重新导入')
    const old = beginImport('.claude/settings.json')
    const latest = beginImport('.claude/settings.json')
    await old('{"old":true}')
    expect((screen.getByText('保存配置') as HTMLButtonElement).disabled).toBe(true)
    await latest('invalid\0')
    expect(screen.getByRole('alert').textContent).toContain('空字符')
    change('.claude/settings.json', '{"new":true}')
    click('保存配置')
    expect(mutate.mock.calls[0][1].config).toBe('{"new":true}')
  })

  it('warns about loopback only on an SSH target', () => {
    const local = editor(<ProfileEditor agent="opencode" providerId="c" />)
    expect(screen.queryByText(/直连时回环地址/)).toBeNull()
    local.unmount()
    editor(<ProfileEditor agent="opencode" providerId="c" />, true)
    expect(screen.getByText(/直连时回环地址/)).toBeTruthy()
  })
})

describe('供应商和路由', () => {
  it('provides twelve editable choices and never forwards the previous key to a preset', () => {
    editor(<ProviderEditor />)
    const buttons = within(screen.getByRole('group', { name: '供应商预设' })).getAllByRole('button')
    expect(buttons).toHaveLength(12)
    const key = screen.getByPlaceholderText('输入 API 密钥') as HTMLInputElement
    click('Ollama')
    expect(key.value).toBe('ollama')
    click('DeepSeek')
    expect(key.value).toBe('')
    fireEvent.change(key, { target: { value: 'sensitive' } })
    click('Qwen')
    expect(key.value).toBe('')
    expect(field('供应商名称').value).toBe('Qwen')
    expect(field('API 协议').value).toBe('chat')
    expect(request).not.toHaveBeenCalled()
  })

  it('retains row identity on reorder and sends only protocol fields', async () => {
    vi.mocked(request).mockResolvedValue({ models: ['beta'] })
    editor(<RouteEditor item={route} />)
    fireEvent.click(screen.getByLabelText('获取模型 · 模型 2'))
    await screen.findByLabelText('模型 2 可用列表')
    fireEvent.click(screen.getByLabelText('上移目标 2'))
    expect(field('供应商 1').value).toBe('b')
    change('模型 1 可用列表', 'beta')
    change('分配策略', 'round_robin')
    click('保存路由组')
    expect(mutate.mock.calls[0][1]).toEqual({
      id: 'r',
      name: 'coding',
      strategy: 'round_robin',
      targets: [
        { providerId: 'b', model: 'beta' },
        { providerId: 'a', model: 'first' },
      ],
    })
  })

  it('prevents mixing Gemini and other protocols in one group', () => {
    editor(<RouteEditor item={route} />)
    change('供应商 2', 'd')
    expect(screen.getByText(/Gemini 协议需要单独/)).toBeTruthy()
    expect((screen.getByText('保存路由组') as HTMLButtonElement).disabled).toBe(true)
  })
})
