import { useState } from 'react'
import { ArrowDown, ArrowUp, Plus, Trash2 } from 'lucide-react'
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

const presets: Record<string, { protocol: Protocol, endpoint: string }> = {
  OpenAI: { protocol: 'openai', endpoint: examples.openai },
  Anthropic: { protocol: 'anthropic', endpoint: examples.anthropic },
  Gemini: { protocol: 'gemini', endpoint: examples.gemini },
  DeepSeek: { protocol: 'chat', endpoint: 'https://api.deepseek.com/v1' },
  Ollama: { protocol: 'chat', endpoint: 'http://127.0.0.1:11434/v1' },
}

export function ProviderEditor({ item, protocol: suggested }: { item?: Provider, protocol?: Protocol }) {
  const { mutate } = useSession()
  const [name, setName] = useState(item?.name || '')
  const [protocol, setProtocol] = useState<Protocol>(item?.protocol ?? suggested ?? 'openai')
  const [baseUrl, setBaseUrl] = useState(item?.baseUrl ?? '')
  const [apiKey, setApiKey] = useState('')
  const [preset, setPreset] = useState('')
  const choosePreset = (next: string) => {
    const defaults = presets[next]
    if (!name.trim() || name === preset) setName(next)
    setProtocol(next === 'OpenAI' && suggested === 'chat' ? 'chat' : defaults?.protocol ?? suggested ?? 'openai')
    setBaseUrl(defaults?.endpoint ?? '')
    setApiKey(next === 'Ollama' ? 'ollama' : '')
    setPreset(next)
  }
  const changed = item && baseUrl.trim() !== item.baseUrl
  const keep = item?.hasKey && !changed
  const save = () => mutate('providers/save', {
    id: item?.id, name: name.trim(), protocol, baseUrl: baseUrl.trim(), apiKey: apiKey.trim(),
  }, '供应商已保存')
  return <Dialog title={item ? '编辑供应商' : '添加供应商'} onSubmit={save} actions={<FormButtons label="保存供应商" />}>
    {!item && <Field label="供应商预设"><select value={preset} onChange={e => choosePreset(e.target.value)}>
      <option value="">自定义</option>
      {Object.keys(presets).map(key => <option key={key} value={key}>{key}</option>)}
    </select></Field>}
    <Field label="供应商名称"><input required value={name} placeholder="例如，团队 API" onChange={e => setName(e.target.value)} /></Field>
    <Field label="API 协议"><select value={protocol} onChange={e => setProtocol(e.target.value as Protocol)}>
      {(Object.keys(protocols) as Protocol[]).map(p => <option key={p} value={p}>{protocols[p]}</option>)}
    </select></Field>
    {suggested && protocol !== suggested && <Alert tone="warning">当前 Agent 直连需要 {protocols[suggested]}。其他协议可通过兼容的网关路由接入。</Alert>}
    <Field label="API 基础地址" hint="请填写 API 根路径，不包含具体的请求端点。">
      <input required value={baseUrl} type="url" spellCheck={false} placeholder={examples[protocol]} onChange={e => setBaseUrl(e.target.value)} />
    </Field>
    {changed && <Alert tone="warning">地址已修改，请核对目标服务并重新填写密钥。</Alert>}
    {preset === 'Ollama' && <small>已填入占位密钥 ollama。直连时 127.0.0.1 指向远端主机。使用本机 Ollama 请配置网关路由。</small>}
    <Field label="API 密钥" hint="直连部署会写入远端配置。使用网关可让上游密钥留在本机。">
      <SecretInput required={!keep} value={apiKey} placeholder={keep ? '留空保留原密钥' : '输入 API 密钥'}
        onChange={e => setApiKey(e.target.value)} />
    </Field>
  </Dialog>
}

export function RouteEditor({ item }: { item?: Route }) {
  const { state, open, mutate } = useSession()
  const [name, setName] = useState(item?.name || '')
  const [strategy, setStrategy] = useState<Route['strategy']>(item?.strategy || 'priority')
  const [targets, setTargets] = useState<Route['targets']>(item?.targets ?? [{ providerId: '', model: '' }])
  const change = (index: number, patch: Partial<Route['targets'][number]>) =>
    setTargets(current => current.map((target, i) => i === index ? { ...target, ...patch } : target))
  const move = (index: number, direction: number) => {
    const next = [...targets]
    const removed = next.splice(index, 1)[0]
    next.splice(index + direction, 0, removed)
    setTargets(next)
  }
  const mixed = new Set(targets.filter(t => t.providerId).map(t =>
    state.providers.find(p => p.id === t.providerId)?.protocol === 'gemini')).size > 1
  const save = () => {
    if (mixed) return
    mutate('routes/save', {
      id: item?.id, name, strategy, targets: targets.map(t => ({ ...t, model: t.model.trim() })),
    }, '路由组已保存')
  }
  return <Dialog title={item ? '编辑路由组' : '创建路由组'} subtitle="Agent 请求模型别名时，Relay 会转发到对应的上游模型。"
    actions={<FormButtons label="保存路由组" disabled={mixed || !state.providers.length} />} onSubmit={save}>
    <Field label="模型别名" hint="最多 64 位，支持字母、数字、点、下划线与短横线。">
      <input value={name} required maxLength={64} pattern="[a-zA-Z0-9._\-]{1,64}" spellCheck={false}
        placeholder="例如，team-coding" onChange={e => setName(e.target.value)} />
    </Field>
    <Field label="分配策略" hint={strategy === 'priority' ? '按列表顺序选择上游，遇到可重试的错误时切换到下一个。' : '轮流选择起始上游，自动跳过冷却中的目标。'}>
      <select value={strategy} onChange={e => setStrategy(e.target.value as Route['strategy'])}>
        <option value="priority">优先级故障转移</option><option value="round_robin">轮询</option>
      </select>
    </Field>
    <div className="spread">
      <strong>上游目标</strong>
      <Button variant="text" icon={Plus} onClick={() => open({ kind: 'provider' })}>添加供应商</Button>
    </div>
    {!state.providers.length ? <Alert>先添加一个供应商，再为路由组指定模型。</Alert> :
      targets.map((target, index) => <div className="route-target" key={index}>
        <div className="spread">
          <strong>目标 {index + 1}</strong>
          <div className="actions">
            <IconButton label="上移" icon={ArrowUp} disabled={!index} onClick={() => move(index, -1)} />
            <IconButton label="下移" icon={ArrowDown} disabled={index === targets.length - 1} onClick={() => move(index, 1)} />
            <IconButton label="移除目标" icon={Trash2} disabled={targets.length === 1}
              onClick={() => setTargets(targets.filter((_, i) => i !== index))} />
          </div>
        </div>
        <div className="target-inputs">
          <select required aria-label={'供应商 ' + (index + 1)} value={target.providerId} onChange={e => change(index, { providerId: e.target.value })}>
            <option value="">选择供应商</option>{state.providers.map(p =>
              <option value={p.id} key={p.id}>{p.name} · {protocols[p.protocol]}</option>)}
          </select>
          <ModelField key={target.providerId} label={'模型 ' + (index + 1)} providerId={target.providerId}
            value={target.model} onChange={model => change(index, { model })} />
        </div>
      </div>)}
    {mixed && <Alert tone="warning">Gemini 协议暂时需要单独的路由组。</Alert>}
    {!!state.providers.length && <Button className="dashed" icon={Plus}
      onClick={() => setTargets([...targets, { providerId: '', model: '' }])}>添加目标</Button>}
    {item && <Alert tone="warning">保存后，新请求将立即使用修改后的路由。</Alert>}
  </Dialog>
}
