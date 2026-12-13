import { useRef, useState } from 'react'
import { FileUp, Plus, SquarePen } from 'lucide-react'
import { agentInfo, agents, compatible, modes, protocols, request, type Agent, type Mode, type Profile } from './api'
import { useSession } from './context'
import { Alert, Button, Dialog, Field, FormButtons } from './ui'
import { ModelField } from './ModelField'

function FileEditor({ path, value, onChange, required }: {
  path: string, value: string, onChange: (text: string) => void, required?: boolean
}) {
  const input = useRef<HTMLInputElement>(null)
  const [error, setError] = useState('')
  const readFile = async (file?: File) => {
    if (!file) return
    if (file.size > 256 * 1024) return setError('文件过大，单个文件最大 256 KiB。')
    try {
      const text = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(await file.arrayBuffer())
      if (text.includes('\0')) return setError('请导入不含空字符的文本文件。')
      setError('')
      onChange(text)
    } catch {
      setError('读取失败，请确认文件使用 UTF-8 编码。')
    }
  }
  return <div className="file-editor">
    <div className="spread">
      <code>~/{path}{!required && '（可选）'}</code>
      <Button variant="text" icon={FileUp} onClick={() => input.current?.click()}>导入文件</Button>
      <input hidden ref={input} type="file" aria-label={'导入 ' + path}
        onChange={e => { void readFile(e.target.files?.[0]); e.target.value = '' }} />
    </div>
    {error && <Alert tone="error">{error}</Alert>}
    <textarea spellCheck={false} autoCapitalize="none" autoComplete="off" rows={required ? 7 : 4}
      value={value} onChange={e => { onChange(e.target.value); setError('') }}
      aria-label={path} required={required} placeholder="拖入文件或粘贴内容（UTF-8，最大 256 KiB）"
      onDragOver={e => e.preventDefault()} onDrop={e => {
        e.preventDefault()
        void readFile(e.dataTransfer.files[0])
      }} />
  </div>
}

export function ProfileEditor({ item, select, mode: initialMode }: { item?: Profile, select?: boolean, mode?: Mode }) {
  const { state, mutate, run, open, selectProfile, close } = useSession()
  const [name, setName] = useState(item?.name || '')
  const [agent, setAgent] = useState<Agent>(item?.agent || 'claude')
  const [mode, setMode] = useState<Mode>(item?.mode ?? initialMode ?? 'custom')
  const [provider, setProvider] = useState(item?.providerId ?? '')
  const [route, setRoute] = useState(item?.routeId ?? '')
  const [model, setModel] = useState(item?.model ?? '')
  const [files, setFiles] = useState<{ config: string, authConfig: string } | undefined>(
    item?.hasConfig || item?.hasAuthConfig ? undefined : { config: '', authConfig: '' })
  const source = agentInfo[agent]
  const direct = mode === 'direct'
  const gateway = mode === 'gateway'
  const custom = mode === 'custom'
  const providers = state.providers.filter(p => p.protocol === source.protocol)
  const routes = state.routes.filter(r => compatible(agent, r, state.providers))
  const providerId = providers.some(p => p.id === provider) ? provider : providers.length === 1 ? providers[0].id : ''
  const endpoint = providers.find(p => p.id === providerId)?.baseUrl ?? ''
  const routeId = routes.some(r => r.id === route) ? route : routes.length === 1 ? routes[0].id : ''
  const authPath = agent === 'codex' && !custom ? '' : source.authPath
  const modeChanged = item && item.mode !== mode && (item.mode === 'custom' || custom)
  const needsRead = !files && modeChanged
  const extra = !files || !!files.config || (!!authPath && !!files.authConfig)
  const save = () => {
    if (needsRead || (direct && !providerId) || (gateway && !routeId)) return
    mutate('profiles/save', {
      id: item?.id, name: name.trim(), agent, mode,
      providerId: direct ? providerId : '', model: direct ? model.trim() : '', routeId: gateway ? routeId : '',
      config: files?.config, authConfig: authPath ? files?.authConfig : '',
    }, '配置文件已保存', savedId => {
      if (select && savedId) selectProfile(savedId)
      close()
    })
  }
  const inputs = files ? <>
    <FileEditor path={source.path} value={files.config} required={custom}
      onChange={config => setFiles({ ...files, config })} />
    {authPath && <FileEditor path={authPath} value={files.authConfig}
      onChange={authConfig => setFiles({ ...files, authConfig })} />}
  </> : <div className="read-files">
    <p>{needsRead ? '切换部署模式前，请检查原配置中的凭据和选项。' : '已有内容默认保留。查看原文可能显示密钥。'}</p>
    <Button icon={SquarePen} onClick={() => run('读取配置中', async () => {
      const raw = await request<{config: string, authConfig: string}>('profiles/read', {id: item?.id})
      setFiles(raw)
    })}>查看并编辑原文</Button>
  </div>
  return <Dialog title={item ? '编辑配置文件' : '新建配置文件'} onSubmit={save}
    actions={<FormButtons label="保存配置" disabled={!!needsRead || (direct && !providerId) || (gateway && !routeId)} />}>
    <div className="grid-two">
      <Field label="配置名称"><input required maxLength={80} placeholder="例如，日常开发" value={name}
        onChange={e => setName(e.target.value)} /></Field>
      <Field label="目标 Agent">
        <select value={agent} onChange={e => {
          setAgent(e.target.value as Agent)
          setProvider(''); setRoute(''); setModel('')
          setFiles(e.target.value === item?.agent && (item.hasConfig || item.hasAuthConfig) ? undefined : { config: '', authConfig: '' })
        }}>
          {agents.map(a => <option value={a} key={a}>{agentInfo[a].name}</option>)}
        </select>
      </Field>
    </div>
    <div className="segmented" role="group" aria-label="部署模式">
      {(['custom', 'direct', 'gateway'] as Mode[]).map(m =>
        <button type="button" key={m} aria-pressed={m === mode} onClick={() => setMode(m)}>{modes[m]}</button>)}
    </div>
    {custom && <Alert tone="warning">部署时会完整替换同名远端文件。请确认文件来源可信，并检查其中的密钥、插件和执行命令。</Alert>}
    {direct && <>
      <Alert>写入模型和 API 密钥，保留其他远端设置。Relay 离线后仍能使用直连配置。</Alert>
      <div className="spread">
        <strong>供应商</strong>
        <Button variant="text" icon={Plus} onClick={() => open({ kind: 'provider', protocol: source.protocol })}>添加供应商</Button>
      </div>
      <select required aria-label="供应商" value={providerId} onChange={e => setProvider(e.target.value)}>
        <option value="">{providers.length ? '选择供应商' : '请添加 ' + protocols[source.protocol] + ' 供应商'}</option>
        {providers.map(p => <option key={p.id} value={p.id}>{p.name} · {protocols[p.protocol]}</option>)}
      </select>
      {/^https?:\/\/(127\.0\.0\.1|localhost|\[::1\])([:/]|$)/i.test(endpoint) &&
        <Alert tone="warning">直连时回环地址指向远端服务器。要使用本机服务，请切换到网关路由。</Alert>}
      <div className="field"><span>模型 ID</span>
        <ModelField key={providerId} providerId={providerId} value={model} onChange={setModel} />
      </div>
    </>}
    {gateway && <>
      <Alert>通过 SSH 反向隧道访问本机网关，使用此路由专属的访问密钥。请保持 Relay 运行并解锁。</Alert>
      {extra && <Alert tone="warning">额外配置也会写入远端。请检查并移除其中不应下发的密钥和凭据。</Alert>}
      <div className="spread">
        <strong>路由组</strong>
        <Button variant="text" icon={Plus} onClick={() => open({ kind: 'route' })}>创建路由组</Button>
      </div>
      <select aria-label="路由组" required value={routeId} onChange={e => setRoute(e.target.value)}>
        <option value="">{routes.length ? '选择路由组' : '暂无与此 Agent 兼容的路由组'}</option>
        {routes.map(r => <option key={r.id} value={r.id}>{r.name} · {r.targets.length} 个目标</option>)}
      </select>
      {agent === 'gemini' && <small>Gemini CLI 需要仅包含 Gemini 协议的路由组。</small>}
    </>}
    {custom || needsRead ? inputs : <details open={!!modeChanged && extra}>
      <summary>额外配置{extra ? '（已有内容）' : '（选填）'}</summary>
      <p>与远端设置合并，Relay 管理的模型和认证字段优先。</p>
      {inputs}
    </details>}
  </Dialog>
}
