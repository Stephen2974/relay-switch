import { useRef, useState, type ReactNode } from 'react'
import { ArrowDown, ArrowUp, Check, GripVertical, Plus, Trash2 } from 'lucide-react'
import { protocols, type Protocol, type Provider, type Route } from './api'
import { useSession } from './context'
import { Alert, Button, Dialog, Field, FormButtons, IconButton, SecretInput } from './ui'
import { ModelField } from './ModelField'

const examples: Record<Protocol, string> = {
  openai: 'https://api.openai.com/v1',
  chat: 'https://api.openai.com/v1',
  anthropic: 'https://api.anthropic.com',
  gemini: 'https://generativelanguage.googleapis.com',
}

type Preset = { name: string; protocol: Protocol; endpoint: string; mark: ReactNode; local?: string }
const presets: Preset[] = [
  {
    name: 'OpenAI',
    protocol: 'openai',
    endpoint: examples.openai,
    mark: (
      <g fill="none" stroke="currentColor" strokeWidth="1.85">
        {[0, 60, 120, 180, 240, 300].map((a) => (
          <path
            key={a}
            transform={'rotate(' + a + ' 12 12)'}
            d="M9 10.3V6.4c0-5.7 7.8-6 9.1-1.1M9 10.3l3-1.8"
          />
        ))}
      </g>
    ),
  },
  {
    name: 'Anthropic',
    protocol: 'anthropic',
    endpoint: examples.anthropic,
    mark: (
      <path
        fill="#D87A50"
        d="M1 19 7 5h4l6 14h-3.6L12 15.5H6L4.6 19Zm6.3-6.4h3.5L9 8.3ZM13.2 5H17l6 14h-3.8Z"
      />
    ),
  },
  {
    name: 'Gemini',
    protocol: 'gemini',
    endpoint: examples.gemini,
    mark: (
      <>
        <path fill="#4978F5" d="M12 0C13 7 17 11 24 12C17 13 13 17 12 24C11 17 7 13 0 12C7 11 11 7 12 0Z" />
        <path fill="#996BF5" d="M0 12C7 11 11 7 12 0V24C11 17 7 13 0 12Z" />
      </>
    ),
  },
  {
    name: 'DeepSeek',
    protocol: 'chat',
    endpoint: 'https://api.deepseek.com/v1',
    mark: (
      <path
        fill="#477DFF"
        fillRule="evenodd"
        d="M1 10Q8 5 14 11Q17 14 19 10Q16 8 17 5Q19 6 20 8Q22 6 24 7Q23 10 21 11C18 21 6 22 1 10ZM7 11a1.2 1.2 0 1 0 .01 0ZM9 6Q12 2 16 8Z"
      />
    ),
  },
  {
    name: 'Qwen',
    protocol: 'chat',
    endpoint: 'https://dashscope.aliyuncs.com/compatible-mode/v1',
    mark: (
      <g fill="#856AF4">
        {[0, 120, 240].map((a) => (
          <path key={a} transform={'rotate(' + a + ' 12 12)'} d="m12 1 7 4v6l-3-2V7l-4-2-5 3V4Z" />
        ))}
        <path d="M12 8 16 15H8Z" />
      </g>
    ),
  },
  {
    name: 'Mistral',
    protocol: 'chat',
    endpoint: 'https://api.mistral.ai/v1',
    mark: (
      <>
        <path fill="#EE562C" d="M2 12H22V20H16V16H8V20H2Z" />
        <path fill="#F9912D" d="M2 8H11V12H2ZM13 8H22V12H13Z" />
        <path fill="#F7BB2E" d="M2 4H8V8H2ZM16 4H22V8H16Z" />
      </>
    ),
  },
  {
    name: 'Groq',
    protocol: 'chat',
    endpoint: 'https://api.groq.com/openai/v1',
    mark: (
      <path
        fill="none"
        stroke="#EF6028"
        strokeWidth="2.6"
        strokeLinecap="round"
        d="M17 11a6.3 6.3 0 1 1 .1-2v7a6 6 0 0 1-9.8 4.3"
      />
    ),
  },
  {
    name: 'xAI',
    protocol: 'openai',
    endpoint: 'https://api.x.ai/v1',
    mark: (
      <path
        fill="currentColor"
        d="M3 3h4.5L21 21h-4.5ZM3 21l6-8 2.2 3-3.7 5ZM13 7.9 20.6 0v17L17 12V8L15 11Z"
      />
    ),
  },
  {
    name: 'OpenRouter',
    protocol: 'chat',
    endpoint: 'https://openrouter.ai/api/v1',
    mark: (
      <path
        fill="none"
        stroke="#7586A5"
        strokeWidth="2.5"
        strokeLinecap="round"
        strokeLinejoin="round"
        d="M2 12h4c5 0 4-7 10-7h5m-4-3 4 3-4 3M5 12c6 0 5 7 11 7h5m-4-3 4 3-4 3"
      />
    ),
  },
  {
    name: 'Ollama',
    protocol: 'chat',
    endpoint: 'http://127.0.0.1:11434/v1',
    local: 'ollama',
    mark: (
      <g stroke="currentColor" strokeWidth="1.7" fill="none" strokeLinecap="round">
        <path d="M7 8C4 0 8-1 10 6h4c2-7 6-6 3 2 6 3 4 14-5 14S1 11 7 8Z" />
        <path d="M9 12h.1M15 12h.1M10 17q2-2 4 0M12 16v1" />
      </g>
    ),
  },
  {
    name: 'LM Studio',
    protocol: 'openai',
    endpoint: 'http://127.0.0.1:1234/v1',
    local: 'lm-studio',
    mark: (
      <g stroke="#8873E8" strokeWidth="2.2" strokeLinecap="round">
        {[0, 30, 60, 90, 120, 150].map((a) => (
          <path key={a} transform={'rotate(' + a + ' 12 12)'} d="M12 2v6m0 8v6" />
        ))}
      </g>
    ),
  },
  {
    name: '自定义',
    protocol: 'openai',
    endpoint: '',
    mark: (
      <path
        fill="none"
        stroke="currentColor"
        strokeWidth="1.9"
        strokeLinecap="round"
        d="M4 7h6m5 0h5M4 17h3m5 0h8M15 7a2.5 2.5 0 1 1-5 0 2.5 2.5 0 1 1 5 0ZM12 17a2.5 2.5 0 1 1-5 0 2.5 2.5 0 1 1 5 0Z"
      />
    ),
  },
]

export function ProviderIcon({ baseUrl }: { baseUrl: string }) {
  const entry =
    presets.find((p) => p.endpoint && (p.endpoint === baseUrl || p.endpoint + '/v1' === baseUrl)) ||
    presets.find((p) => !p.endpoint)
  return (
    <svg viewBox="0 0 24 24" aria-hidden="true">
      {entry?.mark}
    </svg>
  )
}

export function ProviderEditor({ item, protocol: suggested }: { item?: Provider; protocol?: Protocol }) {
  const { mutate, selectedServer } = useSession()
  const [name, setName] = useState(item?.name ?? '')
  const [protocol, setProtocol] = useState<Protocol>(item?.protocol ?? suggested ?? 'openai')
  const [baseUrl, setBaseUrl] = useState(item?.baseUrl ?? '')
  const [apiKey, setApiKey] = useState('')
  const [preset, setPreset] = useState(presets[presets.length - 1])
  const choosePreset = (next: Preset) => {
    if (next === preset) return
    if (!name.trim() || name === preset.name) setName(next.endpoint ? next.name : '')
    const chat = suggested === 'chat' && ['OpenAI', 'LM Studio'].includes(next.name)
    setProtocol(chat ? 'chat' : next.endpoint ? next.protocol : (suggested ?? 'openai'))
    setBaseUrl(next.endpoint)
    // Never carry an API key between services, even before the first save.
    setApiKey(next.local ?? '')
    setPreset(next)
  }
  const changed = item && baseUrl.trim() !== item.baseUrl
  const keep = item?.hasKey && !changed
  const save = () =>
    mutate(
      'providers/save',
      {
        id: item?.id,
        name: name.trim(),
        protocol,
        baseUrl: baseUrl.trim(),
        apiKey: apiKey.trim(),
      },
      '供应商已保存',
    )
  return (
    <Dialog
      wide={!item}
      title={item ? '编辑供应商' : '添加供应商'}
      onSubmit={save}
      actions={<FormButtons label="保存供应商" />}
    >
      <div className="ed-form">
        {!item && (
          <div className="ed-presets" role="group" aria-label="供应商预设">
            {presets.map((option) => (
              <button
                type="button"
                key={option.name}
                aria-pressed={option === preset}
                onClick={() => choosePreset(option)}
                title={option.endpoint || '使用自己的 API 地址'}
              >
                <svg viewBox="0 0 24 24" aria-hidden="true">
                  {option.mark}
                </svg>
                {option.name}
                {option === preset && <Check />}
              </button>
            ))}
          </div>
        )}
        <div className="ed-grid">
          <Field label="供应商名称">
            <input
              required
              value={name}
              maxLength={80}
              placeholder="例如，团队 API"
              onChange={(e) => setName(e.target.value)}
            />
          </Field>
          <Field label="API 协议">
            <select value={protocol} onChange={(e) => setProtocol(e.target.value as Protocol)}>
              {(Object.keys(protocols) as Protocol[]).map((p) => (
                <option key={p} value={p}>
                  {protocols[p]}
                </option>
              ))}
            </select>
          </Field>
        </div>
        {suggested && protocol !== suggested && (
          <Alert tone="warning">
            当前 Agent 直连需要 {protocols[suggested]}。其他协议可通过兼容的网关路由接入。
          </Alert>
        )}
        <Field
          label="API 基础地址"
          hint={
            preset.name === 'Qwen'
              ? '预设为阿里云百炼北京地域。请核对密钥所属地域和计费方案。'
              : '填写 API 根路径，无需附加具体请求端点。'
          }
        >
          <input
            required
            value={baseUrl}
            type="url"
            spellCheck={false}
            maxLength={1024}
            placeholder={examples[protocol]}
            onChange={(e) => {
              setBaseUrl(e.target.value)
              setApiKey('')
            }}
          />
        </Field>
        {changed && <Alert tone="warning">地址已修改，请核对目标服务并重新填写密钥。</Alert>}
        <Field
          label="API 密钥"
          hint={
            preset.local && apiKey === preset.local
              ? '已填入本机占位密钥 ' + preset.local + '。如已启用身份验证，请替换为真实密钥。'
              : '直连时密钥会写入 Agent 配置，使用网关可将供应商密钥保留在保险库中。'
          }
        >
          <SecretInput
            required={!keep}
            value={apiKey}
            placeholder={keep ? '留空保留原密钥' : '输入 API 密钥'}
            onChange={(e) => setApiKey(e.target.value)}
          />
        </Field>
        {selectedServer && preset.local && (
          <small>直连时 127.0.0.1 指向远端主机。使用本机服务请选择网关路由。</small>
        )}
      </div>
    </Dialog>
  )
}

type Row = Route['targets'][number] & { uid: number }
const limit = 32
export function RouteEditor({ item }: { item?: Route }) {
  const { state, open, mutate } = useSession()
  const [name, setName] = useState(item?.name ?? '')
  const [strategy, setStrategy] = useState<Route['strategy']>(item?.strategy ?? 'priority')
  const [targets, setTargets] = useState<Row[]>(() =>
    (item?.targets ?? [{ providerId: '', model: '' }]).map((target, uid) => ({ ...target, uid })),
  )
  const nextId = useRef(targets.length)
  const [dragIndex, setDragIndex] = useState<number>()
  const [dropIndex, setDropIndex] = useState<number>()
  const change = (index: number, patch: Partial<Route['targets'][number]>) =>
    setTargets((current) => current.map((target, i) => (i === index ? { ...target, ...patch } : target)))
  const move = (index: number, to: number) => {
    if (index === to || to < 0 || to >= targets.length) return
    const next = [...targets]
    const [removed] = next.splice(index, 1)
    next.splice(to, 0, removed)
    setTargets(next)
  }
  const finishDrag = () => {
    setDragIndex(undefined)
    setDropIndex(undefined)
  }
  const mixed =
    new Set(
      targets
        .filter((t) => t.providerId)
        .map((t) => state.providers.find((p) => p.id === t.providerId)?.protocol === 'gemini'),
    ).size > 1
  const save = () => {
    if (mixed || !state.providers.length) return
    mutate(
      'routes/save',
      {
        id: item?.id,
        name,
        strategy,
        targets: targets.map(({ providerId, model }) => ({ providerId, model: model.trim() })),
      },
      '路由组已保存',
    )
  }
  return (
    <Dialog
      wide
      title={item ? '编辑路由组' : '创建路由组'}
      onSubmit={save}
      actions={<FormButtons label="保存路由组" disabled={mixed || !state.providers.length} />}
    >
      <div className="ed-form">
        <div className="ed-grid">
          <Field label="模型别名">
            <input
              value={name}
              required
              maxLength={64}
              pattern="[a-zA-Z0-9._\-]{1,64}"
              spellCheck={false}
              title="使用英文字母、数字、点、下划线或短横线，最多 64 个字符。"
              placeholder="例如，team-coding"
              onChange={(e) => setName(e.target.value)}
            />
          </Field>
          <Field label="分配策略">
            <select value={strategy} onChange={(e) => setStrategy(e.target.value as Route['strategy'])}>
              <option value="priority">优先级故障转移</option>
              <option value="round_robin">轮询</option>
            </select>
          </Field>
        </div>
        <small>
          {strategy === 'priority'
            ? '从第一项开始，遇到可重试的错误时按顺序切换到下一项。'
            : '每次请求轮流选择起始目标，自动跳过冷却中的模型。'}
        </small>
        <div className="ed-section">
          <div className="ed-pair">
            <strong>
              上游目标{' '}
              <span className="ed-count">
                {targets.length} / {limit}
              </span>
            </strong>
            <Button variant="text" icon={Plus} onClick={() => open({ kind: 'provider' })}>
              添加供应商
            </Button>
          </div>
          {!state.providers.length ? (
            <Alert>请先添加供应商，再设置上游模型。</Alert>
          ) : (
            <div className="ed-targets">
              {targets.map(({ uid, providerId, model }, index) => (
                <div
                  key={uid}
                  className="ed-target"
                  data-over={dropIndex === index && dragIndex !== index}
                  onDragOver={(event) => {
                    if (dragIndex === undefined) return
                    event.preventDefault()
                    event.dataTransfer.dropEffect = 'move'
                    setDropIndex(index)
                  }}
                  onDrop={(event) => {
                    if (dragIndex === undefined) return
                    event.preventDefault()
                    move(dragIndex, index)
                    finishDrag()
                  }}
                >
                  <span
                    className="ed-handle"
                    title="拖动调整优先顺序"
                    draggable
                    onDragStart={(event) => {
                      event.dataTransfer.effectAllowed = 'move'
                      event.dataTransfer.setData('application/x-relay-position', String(index))
                      setDragIndex(index)
                    }}
                    onDragEnd={finishDrag}
                  >
                    <GripVertical />
                    {index + 1}
                  </span>
                  <select
                    required
                    aria-label={'供应商 ' + (index + 1)}
                    value={providerId}
                    onChange={(e) => change(index, { providerId: e.target.value })}
                  >
                    <option value="">选择供应商</option>
                    {state.providers.map((p) => (
                      <option value={p.id} key={p.id}>
                        {p.name} · {protocols[p.protocol]}
                      </option>
                    ))}
                  </select>
                  <ModelField
                    compact
                    key={providerId}
                    label={'模型 ' + (index + 1)}
                    providerId={providerId}
                    value={model}
                    onChange={(model) => change(index, { model })}
                  />
                  <div className="ed-reorder">
                    <IconButton
                      label={'上移目标 ' + (index + 1)}
                      icon={ArrowUp}
                      disabled={!index}
                      onClick={() => move(index, index - 1)}
                    />
                    <IconButton
                      label={'下移目标 ' + (index + 1)}
                      icon={ArrowDown}
                      disabled={index === targets.length - 1}
                      onClick={() => move(index, index + 1)}
                    />
                    <IconButton
                      label={'移除目标 ' + (index + 1)}
                      icon={Trash2}
                      className="remove"
                      disabled={targets.length === 1}
                      onClick={() => setTargets(targets.filter((t) => t.uid !== uid))}
                    />
                  </div>
                </div>
              ))}
            </div>
          )}
          {!!state.providers.length && (
            <Button
              className="ed-add"
              icon={Plus}
              disabled={targets.length >= limit}
              onClick={() => setTargets([...targets, { uid: nextId.current++, providerId: '', model: '' }])}
            >
              添加目标
            </Button>
          )}
        </div>
        {mixed && <Alert tone="warning">Gemini 协议需要单独的路由组。</Alert>}
        {item && <Alert tone="warning">保存后，新请求将立即使用修改后的路由。</Alert>}
      </div>
    </Dialog>
  )
}
