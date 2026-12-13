import { useEffect, useId, useRef, useState } from 'react'
import { Cable, FileCode2, FileUp, Network, Plus, SquarePen } from 'lucide-react'
import {
  agentInfo,
  agents,
  compatible,
  modes,
  protocols,
  request,
  type Agent,
  type Mode,
  type Profile,
} from './api'
import { useSession } from './context'
import { Alert, Button, Dialog, Field, FormButtons } from './ui'
import { ModelField } from './ModelField'

type Props = {
  item?: Profile
  select?: boolean
  mode?: Mode
  agent?: Agent
  providerId?: string
  routeId?: string
  model?: string
  duplicate?: boolean
}
type Files = { config: string; authConfig: string }
const blank: Files = { config: '', authConfig: '' }
const tabs = [
  { key: 'direct', icon: Cable },
  { key: 'gateway', icon: Network },
  { key: 'custom', icon: FileCode2 },
] as const
const effortOptions = [
  ['', '保留原设置'],
  ['none', '关闭'],
  ['minimal', '最低'],
  ['low', '低'],
  ['medium', '中'],
  ['high', '高'],
  ['xhigh', '超高'],
  ['max', '最大'],
  ['ultra', '极高'],
] as const

function FileEditor({
  path,
  value,
  onChange,
  required,
  onBlocked,
}: {
  path: string
  value: string
  onChange: (text: string) => void
  required?: boolean
  onBlocked: (blocked: boolean) => void
}) {
  const input = useRef<HTMLInputElement>(null)
  const reader = useRef(0)
  const [error, setError] = useState('')
  const [dragging, setDragging] = useState(false)
  const [reading, setReading] = useState(false)
  useEffect(
    () => () => {
      reader.current++
    },
    [],
  )
  const clearError = () => {
    setError('')
    onBlocked(false)
  }
  const readFile = async (file?: File) => {
    if (!file) return
    const ticket = ++reader.current
    onBlocked(true)
    setError('')
    setReading(true)
    try {
      if (file.size > 256 * 1024) return setError('单个文件最大 256 KiB，已保留原有内容。')
      const bytes = await file.arrayBuffer()
      if (reader.current !== ticket) return
      const text = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(bytes)
      if (text.includes('\0')) return setError('请导入不含空字符的 UTF-8 文本。')
      onChange(text)
      onBlocked(false)
    } catch {
      if (reader.current === ticket) setError('读取失败，请确认文件使用 UTF-8 编码。')
    } finally {
      if (reader.current === ticket) setReading(false)
    }
  }
  return (
    <div className="ed-file">
      <div className="ed-pair">
        <code>
          ~/{path}
          {!required && '（可选）'}
        </code>
        <Button variant="text" icon={FileUp} loading={reading} onClick={() => input.current?.click()}>
          导入文件
        </Button>
        <input
          hidden
          ref={input}
          type="file"
          aria-label={'导入 ' + path}
          onChange={(e) => {
            void readFile(e.target.files?.[0])
            e.target.value = ''
          }}
        />
      </div>
      {error && (
        <Alert tone="error">
          {error}
          <Button variant="text" onClick={clearError}>
            {value ? '保留原内容' : '取消导入'}
          </Button>
        </Alert>
      )}
      <textarea
        spellCheck={false}
        autoCapitalize="none"
        autoComplete="off"
        rows={required ? 6 : 4}
        value={value}
        readOnly={reading}
        onChange={(e) => {
          if (!reading) {
            onChange(e.target.value)
            if (error) clearError()
          }
        }}
        aria-label={path}
        required={required}
        placeholder="拖入文件或粘贴内容（UTF-8，最大 256 KiB）"
        className={dragging ? 'ed-dragging' : undefined}
        onDragOver={(e) => {
          e.preventDefault()
          setDragging(true)
        }}
        onDragLeave={() => setDragging(false)}
        onDrop={(e) => {
          e.preventDefault()
          setDragging(false)
          void readFile(e.dataTransfer.files[0])
        }}
      />
    </div>
  )
}

function copyName(name: string, profiles: Profile[]) {
  const used = new Set(profiles.map((p) => p.name.toLowerCase()))
  const root = Array.from(name).slice(0, 65).join('') + ' 副本'
  let result = root
  for (let i = 2; used.has(result.toLowerCase()); i++) result = root + ' ' + i
  return result
}

export function ProfileEditor({
  item,
  select,
  mode: initialMode,
  agent: initialAgent,
  providerId: initialProvider,
  routeId: initialRoute,
  model: initialModel,
  duplicate,
}: Props) {
  const { state, mutate, run, open, selectProfile, close, selectedServer } = useSession()
  const [name, setName] = useState(() =>
    duplicate && item ? copyName(item.name, state.profiles) : (item?.name ?? ''),
  )
  const [agent, setAgent] = useState<Agent>(item?.agent ?? initialAgent ?? 'claude')
  const [mode, setMode] = useState<Mode>(item?.mode ?? initialMode ?? (initialRoute ? 'gateway' : 'direct'))
  const [provider, setProvider] = useState(item?.providerId ?? initialProvider ?? '')
  const [route, setRoute] = useState(item?.routeId ?? initialRoute ?? '')
  const [model, setModel] = useState(item?.model ?? initialModel ?? '')
  const [effort, setEffort] = useState(item?.effort ?? '')
  const [tiers, setTiers] = useState({
    haiku: item?.haiku ?? '',
    sonnet: item?.sonnet ?? '',
    opus: item?.opus ?? '',
  })
  const [drafts, setDrafts] = useState<Partial<Record<Agent, Files>>>({})
  const [blockedFiles, setBlockedFiles] = useState<Partial<Record<keyof Files, boolean>>>({})
  const [copyState, setCopyState] = useState<'reading' | 'error' | 'ready'>(
    duplicate && item ? 'reading' : 'ready',
  )
  const [showSource, setShowSource] = useState(false)
  const modelsId = useId()
  const source = agentInfo[agent]
  const direct = mode === 'direct'
  const gateway = mode === 'gateway'
  const custom = mode === 'custom'
  const useTiers = agent === 'claude' && direct
  const useEffort = agent === 'codex' && !custom
  const providers = state.providers.filter((p) => p.protocol === source.protocol)
  const routes = state.routes.filter((r) => compatible(agent, r, state.providers))
  const providerId = providers.some((p) => p.id === provider)
    ? provider
    : !provider && providers.length === 1
      ? providers[0].id
      : ''
  const endpoint = providers.find((p) => p.id === providerId)?.baseUrl ?? ''
  const routeId = routes.some((r) => r.id === route)
    ? route
    : !route && routes.length === 1
      ? routes[0].id
      : ''
  const group = routes.find((r) => r.id === routeId)
  const authPath = agent === 'codex' && !custom ? '' : source.authPath
  const sameAgent = item?.agent === agent
  const existing = sameAgent && (item.hasConfig || item.hasAuthConfig)
  const files = drafts[agent] ?? (existing ? undefined : blank)
  const modeChanged = sameAgent && item.mode !== mode && (item.mode === 'custom' || custom)
  const concealed = existing && !showSource
  const needsReview = concealed && modeChanged
  const extra = !files || !!files.config || (!!authPath && !!files.authConfig)
  // Keep both fields mounted until every selected file has been read, replaced
  // or explicitly dismissed. A stale auth file must never be saved silently.
  const blocked = !!(blockedFiles.config || blockedFiles.authConfig)
  const disabled =
    blocked || copyState !== 'ready' || needsReview || (direct && !providerId) || (gateway && !routeId)

  // Only the explicit Duplicate action retrieves the source from the vault.
  // Never read a local Agent's own files on mount or show a credential implicitly.
  useEffect(() => {
    if (copyState !== 'reading' || !item) return
    const { id, agent } = item
    let active = true
    void request<Files>('profiles/read', { id }).then(
      (raw) => {
        if (!active) return
        setDrafts((all) => ({ ...all, [agent]: raw }))
        setCopyState('ready')
      },
      () => {
        if (active) setCopyState('error')
      },
    )
    return () => {
      active = false
    }
  }, [copyState, item?.id, item?.agent])

  const updateFile = (field: keyof Files, value: string) =>
    setDrafts((all) => ({
      ...all,
      [agent]: { ...(all[agent] ?? blank), [field]: value },
    }))
  const reveal = () => {
    if (files) return setShowSource(true)
    void run('读取配置中', async () => {
      const raw = await request<Files>('profiles/read', { id: item?.id })
      setDrafts((all) => ({ ...all, [agent]: raw }))
      setShowSource(true)
    })
  }
  const save = () => {
    if (disabled) return
    mutate(
      'profiles/save',
      {
        ...(item && !duplicate ? { id: item.id } : {}),
        name: name.trim(),
        agent,
        mode,
        providerId: direct ? providerId : '',
        model: direct ? model.trim() : '',
        routeId: gateway ? routeId : '',
        config: files?.config,
        authConfig: authPath ? files?.authConfig : '',
        effort: useEffort ? effort : '',
        haiku: useTiers ? tiers.haiku.trim() : '',
        sonnet: useTiers ? tiers.sonnet.trim() : '',
        opus: useTiers ? tiers.opus.trim() : '',
      },
      duplicate ? '已保存配置副本' : '配置已保存',
      (savedId) => {
        if (select && savedId) selectProfile(savedId)
        close()
      },
    )
  }
  const inputs =
    files && !concealed ? (
      <>
        <FileEditor
          key={source.path}
          path={source.path}
          value={files.config}
          required={custom && (agent !== 'gemini' || !files.authConfig)}
          onBlocked={(config) => setBlockedFiles((all) => ({ ...all, config }))}
          onChange={(value) => updateFile('config', value)}
        />
        {authPath && (
          <FileEditor
            key={authPath}
            path={authPath}
            value={files.authConfig}
            onBlocked={(authConfig) => setBlockedFiles((all) => ({ ...all, authConfig }))}
            onChange={(value) => updateFile('authConfig', value)}
          />
        )}
      </>
    ) : (
      <div className="ed-read">
        <small>
          {needsReview
            ? '切换模式前，请确认原文件中的密钥和其他选项。'
            : '原有文件内容会保留。查看原文可能显示密钥。'}
        </small>
        <Button icon={SquarePen} onClick={reveal} disabled={copyState !== 'ready'}>
          查看并编辑原文
        </Button>
      </div>
    )

  return (
    <Dialog
      wide
      title={duplicate ? '复制配置' : item ? '编辑配置' : '新建配置'}
      onSubmit={save}
      actions={<FormButtons label={duplicate ? '保存副本' : '保存配置'} disabled={disabled} />}
    >
      <div className="ed-form">
        {copyState === 'error' && (
          <Alert tone="error">
            无法读取原配置，请重试或重新解锁保险库。
            <Button variant="text" onClick={() => setCopyState('reading')}>
              重试
            </Button>
          </Alert>
        )}
        {copyState === 'reading' && <small role="status">正在读取保险库中的原配置…</small>}
        <div className="ed-grid">
          <Field label="配置名称">
            <input
              required
              maxLength={80}
              placeholder="例如，日常开发"
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
          </Field>
          <Field label="目标 Agent">
            <select
              value={agent}
              disabled={blocked}
              onChange={(e) => {
                setAgent(e.target.value as Agent)
                setProvider('')
                setRoute('')
                setModel('')
                setShowSource(false)
              }}
            >
              {agents.map((a) => (
                <option value={a} key={a}>
                  {agentInfo[a].name}
                </option>
              ))}
            </select>
          </Field>
        </div>
        <div className="ed-section">
          <div className="ed-tabs" role="group" aria-label="配置方式">
            {tabs.map(({ key, icon: Icon }) => (
              <button
                type="button"
                key={key}
                aria-pressed={key === mode}
                disabled={blocked}
                onClick={() => setMode(key)}
              >
                <Icon />
                {modes[key]}
              </button>
            ))}
          </div>
          {direct && (
            <small>
              将供应商密钥和模型写入{selectedServer ? '服务器' : '本机'}的 {source.name} 配置，退出 Relay
              后仍可使用。
            </small>
          )}
          {gateway && (
            <small>
              {selectedServer ? '通过 SSH 反向隧道访问本机网关。' : '通过本机网关访问上游模型。'}使用时请保持
              Relay 运行并解锁。
            </small>
          )}
        </div>

        {direct && (
          <>
            <div className="ed-grid ed-source">
              <div className="ed-section">
                <div className="ed-pair">
                  <strong>供应商</strong>
                  <Button
                    variant="text"
                    icon={Plus}
                    onClick={() => open({ kind: 'provider', protocol: source.protocol })}
                  >
                    添加供应商
                  </Button>
                </div>
                <select
                  required
                  aria-label="供应商"
                  value={providerId}
                  onChange={(e) => setProvider(e.target.value)}
                >
                  <option value="">{providers.length ? '选择供应商' : '请先添加兼容的供应商'}</option>
                  {providers.map((p) => (
                    <option value={p.id} key={p.id}>
                      {p.name}
                    </option>
                  ))}
                </select>
              </div>
              <div className="ed-section">
                <div className="ed-pair">
                  <strong>模型 ID</strong>
                </div>
                <ModelField
                  key={providerId}
                  providerId={providerId}
                  value={model}
                  onChange={setModel}
                  listId={modelsId}
                />
              </div>
            </div>
            {!providers.length && (
              <small>
                {source.name} 直连需要 {protocols[source.protocol]} 协议。也可以选择网关路由。
              </small>
            )}
            {selectedServer && /^https?:\/\/(127\.0\.0\.1|localhost|\[::1\])([:/]|$)/i.test(endpoint) && (
              <Alert tone="warning">直连时回环地址指向远端服务器。要使用本机服务，请切换到网关路由。</Alert>
            )}
          </>
        )}
        {gateway && (
          <>
            <div className="ed-section">
              <div className="ed-pair">
                <strong>路由组</strong>
                <Button variant="text" icon={Plus} onClick={() => open({ kind: 'route' })}>
                  创建路由组
                </Button>
              </div>
              <select aria-label="路由组" required value={routeId} onChange={(e) => setRoute(e.target.value)}>
                <option value="">{routes.length ? '选择路由组' : '暂无与此 Agent 兼容的路由组'}</option>
                {routes.map((r) => (
                  <option key={r.id} value={r.id}>
                    {r.name} · {r.targets.length} 个目标
                  </option>
                ))}
              </select>
              {group && (
                <small className="ed-chain">
                  {group.strategy === 'priority' ? '按顺序切换' : '轮询'} ·{' '}
                  {group.targets
                    .map(
                      (t) => (state.providers.find((p) => p.id === t.providerId)?.name || '') + '/' + t.model,
                    )
                    .join(' → ')}
                </small>
              )}
              {agent === 'gemini' && <small>Gemini CLI 需要仅包含 Gemini 协议的路由组。</small>}
            </div>
            {extra && (
              <Alert tone="warning">
                额外配置也会写入{selectedServer ? '远端' : '本机'}。请检查其中的密钥、凭据和执行命令。
              </Alert>
            )}
          </>
        )}
        {useEffort && (
          <div className="ed-effort">
            <Field label="推理强度">
              <select value={effort} onChange={(e) => setEffort(e.target.value)}>
                {effortOptions.map(([value, label]) => (
                  <option key={value} value={value}>
                    {value ? label + ' · ' + value : label}
                  </option>
                ))}
              </select>
            </Field>
            <small>
              {effort === 'max' || effort === 'ultra'
                ? '此档位需要模型和 Codex 客户端同时支持。'
                : '可用档位取决于模型。较高的强度通常需要更多时间和 Token。'}
            </small>
          </div>
        )}
        {useTiers && (
          <details className="ed-fold" open={Object.values(tiers).some(Boolean) || undefined}>
            <summary>
              分档模型 <span>未指定时跟随主模型</span>
            </summary>
            <div className="ed-tiers">
              {(['haiku', 'sonnet', 'opus'] as const).map((tier) => (
                <Field key={tier} label={tier[0].toUpperCase() + tier.slice(1)}>
                  <input
                    value={tiers[tier]}
                    list={modelsId}
                    maxLength={200}
                    spellCheck={false}
                    autoComplete="off"
                    placeholder="跟随主模型"
                    onChange={(e) => setTiers({ ...tiers, [tier]: e.target.value })}
                  />
                </Field>
              ))}
            </div>
          </details>
        )}
        {custom && (
          <Alert tone="warning">
            {agent === 'gemini' && '可只提供 .env 或 settings.json，留空的文件不会改动。'}
            应用时会完整替换同名文件。请先核实文件来源，检查密钥、插件和执行命令。
          </Alert>
        )}
        {custom || needsReview ? (
          inputs
        ) : (
          <details className="ed-fold" open={!!modeChanged && extra}>
            <summary>
              额外配置 <span>{blocked ? '导入尚未完成' : extra ? '已有内容' : '选填'}</span>
            </summary>
            <small>与已有设置合并，Relay 管理的模型和认证字段优先。</small>
            {inputs}
          </details>
        )}
      </div>
    </Dialog>
  )
}
