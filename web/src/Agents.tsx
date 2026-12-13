import { useEffect, useRef, useState, type KeyboardEvent } from 'react'
import {
  ArrowLeftRight,
  Check,
  ChevronDown,
  ChevronRight,
  CirclePlus,
  Ellipsis,
  FileCode2,
  FileDown,
  FolderOpen,
  Gauge,
  History,
  Layers3,
  Monitor,
  Pencil,
  Plus,
  RotateCcw,
  Save,
  Server,
  Settings2,
  SquareTerminal,
  Trash2,
  Unplug,
  Waypoints,
  Zap,
} from 'lucide-react'
import {
  agentInfo,
  agents,
  compatible,
  modes,
  profileTarget,
  protocols,
  workspaceLabel,
  historyActions,
  tunnelNames,
  type Agent,
  type Profile,
  type Provider,
  type State,
} from './api'
import { useSession } from './context'
import { AgentMark, Alert, Badge, Button, Dialog, Field, FormButtons, IconButton, SearchField } from './ui'
import { ModelField } from './ModelField'
import { ProviderIcon } from './RoutingEditors'

export function AgentHome() {
  const { state, open, navigate, connect, review } = useSession()
  const { workspace: w } = state
  const recent = state.history.filter((h) => h.serverId === w.id).slice(0, 3)
  const hostname = w.local ? '本机' : w.name
  return (
    <div className="agents-home">
      <div className="workspace-row">
        <div className="location">
          {w.local ? <Monitor /> : <Server />}
          <h1>{hostname}</h1>
          <span className="location-sep">/</span>
          <span className="location-path" title={w.endpoint}>
            {w.endpoint}
          </span>
          {!w.local && (
            <Badge tone={w.online ? 'good' : 'red'}>{w.online ? 'SSH 已连接' : 'SSH 已断开'}</Badge>
          )}
        </div>
        <div className="actions">
          {!w.local && (
            <Button icon={Unplug} onClick={() => connect()}>
              返回本机
            </Button>
          )}
          <Button icon={SquareTerminal} onClick={() => open({ kind: 'connect' })}>
            {w.local ? '连接服务器' : '切换服务器'}
          </Button>
        </div>
      </div>
      {!w.online && (
        <Alert tone="warning">
          连接已断开，已暂停对这台服务器的操作。
          <Button variant="text" onClick={() => connect(w.id)}>
            重新连接
          </Button>
        </Alert>
      )}
      <section className="panel agent-list" aria-label="Agent 配置">
        {agents.map((a) => (
          <AgentRow key={a} agent={a} />
        ))}
      </section>
      <section className="scheme-area">
        <div className="section-title">
          <h2>
            <Layers3 />
            方案
          </h2>
          <div className="actions">
            <Button variant="ghost" icon={Plus} onClick={() => open({ kind: 'preset' })}>
              {state.profiles.length ? '保存当前方案' : '新建方案'}
            </Button>
          </div>
        </div>
        {state.presets.length ? (
          <div className="schemes">
            {state.presets.map((p) => {
              const picks = agents.filter((a) => p.picks[a])
              const live =
                picks.every((a) => {
                  const info = w.agents[a]
                  return info?.profileId === p.picks[a] && !info?.modified && !info?.outdated && !info?.error
                }) && w.online
              return (
                <div key={p.id} className={'scheme-chip' + (live ? ' selected' : '')}>
                  <button
                    title={picks.map((a) => agentInfo[a].name).join(' · ')}
                    disabled={!w.online}
                    onClick={() => review({ presetId: p.id }, true)}
                  >
                    {live && <Check />}
                    <strong>{p.name}</strong>
                    <span>
                      {picks.map((a) => (
                        <AgentMark agent={a} key={a} />
                      ))}
                    </span>
                  </button>
                  <IconButton
                    icon={Ellipsis}
                    label={'管理方案 ' + p.name}
                    onClick={() => open({ kind: 'preset', item: p })}
                  />
                </div>
              )
            })}
          </div>
        ) : (
          <div className="empty-scheme">
            <span>为多个 Agent 选好配置后，保存为一套方案，下次可一起切换。</span>
          </div>
        )}
      </section>
      <section className="recents">
        <div className="section-title">
          <h2>
            <History />
            最近切换
          </h2>
          <Button variant="ghost" onClick={() => navigate('history')}>
            全部记录
            <ChevronRight />
          </Button>
        </div>
        {recent.length ? (
          <div className="panel compact-list">
            {recent.map((h) => (
              <div className="compact-row" key={h.id}>
                <AgentMark agent={h.agent} />
                <span>{agentInfo[h.agent].name}</span>
                <span className="muted">{historyActions[h.action]}</span>
                <strong>{h.action === 'restore' ? '从「' + h.profileName + '」退出' : h.profileName}</strong>
                <small>
                  {new Date(h.time).toLocaleString('zh-CN', {
                    month: 'short',
                    day: 'numeric',
                    hour: '2-digit',
                    minute: '2-digit',
                  })}
                </small>
                {h.canRollback && (
                  <Button
                    variant="ghost"
                    icon={RotateCcw}
                    disabled={!w.online}
                    onClick={() => open({ kind: 'rollback', item: h })}
                  >
                    撤销
                  </Button>
                )}
              </div>
            ))}
          </div>
        ) : (
          <p className="quiet-hint">切换前会自动备份文件。你可以在这里撤销最近的改动。</p>
        )}
      </section>
    </div>
  )
}

function liveName(state: State, agent: Agent, profile?: Profile) {
  const status = state.workspace.agents[agent]
  if (!status) return '正在读取'
  if (status.error) return '读取失败'
  if (status.portMismatch) return '网关端口已变更'
  if (status.modified) return '文件已在外部更改'
  if (status.outdated) return '配置已更新，尚未应用'
  if (profile) {
    if (profile.mode === 'gateway') {
      if (!state.gatewayOnline) return '网关未启动'
      if (!state.workspace.local && state.workspace.tunnel !== 'online')
        return 'SSH 隧道' + tunnelNames[state.workspace.tunnel]
      const r = state.routes.find((r) => r.id === profile.routeId)
      if (r?.targets.length === 1) {
        const target = r.targets[0]
        return [state.providers.find((p) => p.id === target.providerId)?.name, target.model]
          .filter(Boolean)
          .join(' · ')
      }
      if (r)
        return [
          r.name,
          r.strategy === 'priority' ? '优先级故障转移' : '轮询',
          r.targets.length + ' 个目标',
        ].join(' · ')
      return '未找到路由组'
    }
    const mode = profile.mode === 'direct' ? '直连' : '自定义'
    const provider = state.providers.find((p) => p.id === profile.providerId)
    return [mode, provider?.name, status.model && status.model !== profile.name ? status.model : null]
      .filter(Boolean)
      .join(' · ')
  }
  if (status.exists && !status.valid) return '暂时无法解析配置'
  if (status.exists) return [status.provider || '当前文件', status.model || '默认模型'].join(' · ')
  return '尚未配置'
}

function AgentRow({ agent }: { agent: Agent }) {
  const { state, open, review } = useSession()
  const w = state.workspace
  const source = agentInfo[agent]
  const status = w.agents[agent]
  const current = state.profiles.find((p) => p.id === status?.profileId)
  const usingGateway = current?.mode === 'gateway'
  const route = usingGateway ? state.routes.find((r) => r.id === current.routeId) : undefined
  const sourceId = route?.targets.length === 1 ? route.targets[0].providerId : current?.providerId
  const provider = sourceId ? state.providers.find((p) => p.id === sourceId) : undefined
  const history = state.history.find((h) => h.serverId === w.id && h.agent === agent && h.canRollback)
  const description = liveName(state, agent, current)
  const [menu, setMenu] = useState(false)
  const btn = useRef<HTMLButtonElement>(null)
  const popup = useRef<HTMLDivElement>(null)
  const dismiss = () => {
    setMenu(false)
    btn.current?.focus({ preventScroll: true })
  }
  useEffect(() => {
    if (menu) popup.current?.querySelector<HTMLButtonElement>('button:enabled')?.focus()
  }, [menu])
  const menuKey = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key === 'Escape' && menu) {
      e.preventDefault()
      dismiss()
      return
    }
    if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return
    e.preventDefault()
    if (!popup.current) {
      setMenu(true)
      return
    }
    const items = Array.from(popup.current.querySelectorAll<HTMLButtonElement>('button:enabled'))
    const index = items.findIndex((item) => item === e.target)
    items[(index + (e.key === 'ArrowDown' ? 1 : -1) + items.length) % items.length]?.focus()
  }
  const gatewayDown = usingGateway && (!state.gatewayOnline || (!w.local && w.tunnel !== 'online'))
  const caution =
    status?.error || status?.modified || status?.outdated || (status?.exists && !status?.valid) || gatewayDown
  return (
    <div className="agent-row">
      <AgentMark agent={agent} />
      <div className="agent-copy">
        <strong>{source.name}</strong>
        <div title={status?.error || description} className="agent-info">
          <i className={'dot ' + (!w.online || caution ? 'amber' : status?.exists ? 'green' : '')} />
          <span>{status?.error || description}</span>
        </div>
      </div>
      <div className="agent-accessories">
        {agent === 'codex' && status?.effort && (
          <Badge>
            <Gauge />
            {status.effort}
          </Badge>
        )}
        {usingGateway && (
          <Badge tone={gatewayDown ? 'amber' : 'indigo'}>
            <Waypoints />
            网关
          </Badge>
        )}
      </div>
      <button
        type="button"
        className={'model-select' + (!current ? ' free' : '')}
        disabled={!w.online}
        aria-label={'切换 ' + source.name + ' 配置'}
        onClick={() => open({ kind: 'pick', agent })}
      >
        {provider && !status?.modified ? (
          <ProviderIcon baseUrl={provider.baseUrl} />
        ) : usingGateway ? (
          <Waypoints />
        ) : current ? (
          <FileCode2 />
        ) : (
          <ArrowLeftRight />
        )}
        <span>{current && !status?.modified ? current.name : status?.model || '选择配置或模型'}</span>
        <ChevronDown />
      </button>
      <input
        type="checkbox"
        role="switch"
        aria-label={source.name + ' 接管'}
        checked={!!current}
        disabled={!w.online}
        title={current ? '退出接管并预览恢复最初的文件' : '选择配置，交给 Relay 管理'}
        onChange={() => (current ? review({ restoreAgent: agent }, true) : open({ kind: 'pick', agent }))}
      />
      <div
        className="more-holder"
        onBlur={(e) => {
          if (!e.currentTarget.contains(e.relatedTarget)) setMenu(false)
        }}
        onKeyDown={menuKey}
      >
        <button
          className="icon-button"
          type="button"
          ref={btn}
          aria-label={source.name + ' 更多操作'}
          aria-expanded={menu}
          onClick={() => setMenu(!menu)}
        >
          <Ellipsis />
        </button>
        {menu && (
          <div className="menu-popup" ref={popup} onMouseDown={(e) => e.preventDefault()} onClick={dismiss}>
            <button onClick={() => open({ kind: 'profile', agent, select: w.online })}>
              <Plus />
              新建配置
            </button>
            <button onClick={() => open({ kind: 'profile', agent, mode: 'custom', select: w.online })}>
              <FolderOpen />
              导入文件
            </button>
            <button disabled={!w.online || !status?.exists} onClick={() => open({ kind: 'capture', agent })}>
              <FileDown />
              保存当前文件
            </button>
            {current && (
              <button onClick={() => open({ kind: 'profile', item: current })}>
                <Pencil />
                编辑所选配置
              </button>
            )}
            {history && (
              <button disabled={!w.online} onClick={() => open({ kind: 'rollback', item: history })}>
                <RotateCcw />
                撤销上次切换
              </button>
            )}
          </div>
        )}
      </div>
    </div>
  )
}

function ProviderChoice({ agent, provider, live }: { agent: Agent; provider: Provider; live: boolean }) {
  const { review, state } = useSession()
  const [model, setModel] = useState('')
  const [gateway, setGateway] = useState(false)
  const incompatible = provider.protocol !== agentInfo[agent].protocol
  const viaGateway = gateway || incompatible
  const loopback = /^https?:\/\/(127\.0\.0\.1|localhost|\[::1\])([:/]|$)/i.test(provider.baseUrl)
  return (
    <div className="provider-choice">
      <div className="spread">
        <strong>{provider.name}</strong>
        <small>{protocols[provider.protocol]}</small>
      </div>
      <ModelField providerId={provider.id} value={model} onChange={setModel} />
      {incompatible ? (
        <small>使用本机网关进行协议转换，并自动创建单模型路由。</small>
      ) : (
        <label className="check">
          <input type="checkbox" checked={gateway} onChange={(e) => setGateway(e.target.checked)} />
          使用本机网关
        </label>
      )}
      {!incompatible && (
        <small>
          {viaGateway
            ? '请求经过 Relay，请保持应用运行。'
            : '直连将把供应商密钥写入' + (state.workspace.local ? '本机' : '远端') + '配置。'}
        </small>
      )}
      {!state.workspace.local && !viaGateway && loopback && (
        <Alert tone="warning">直连时回环地址指向远端服务器。要访问本机服务，请勾选「使用本机网关」。</Alert>
      )}
      <Button
        variant="primary"
        disabled={!live || !model.trim() || (viaGateway && !state.gatewayOnline)}
        onClick={() =>
          review(
            { quick: { agent, providerId: provider.id, model: model.trim(), gateway: viaGateway } },
            true,
          )
        }
      >
        预览并切换 <ChevronRight />
      </Button>
    </div>
  )
}

export function Picker({ agent, providerId }: { agent: Agent; providerId?: string }) {
  const { state, open, review } = useSession()
  const [query, setQuery] = useState('')
  const [chosen, choose] = useState(providerId || '')
  const targetId = useRef(state.workspace.id).current
  const live = state.workspace.online && state.workspace.id === targetId
  const list = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const selector = chosen ? '.provider-choice input' : 'input[type="search"]'
    list.current?.closest('dialog')?.querySelector<HTMLInputElement>(selector)?.focus()
  }, [chosen])
  const source = agentInfo[agent]
  const status = state.workspace.agents[agent]
  const profiles = state.profiles.filter((p) => p.agent === agent)
  const matches = (...items: string[]) => items.join(' ').toLowerCase().includes(query.toLowerCase().trim())
  const filtered = profiles.filter((p) => matches(p.name, profileTarget(p, state)))
  const groups = state.routes.filter(
    (r) => compatible(agent, r, state.providers) && matches(r.name, ...r.targets.map((t) => t.model)),
  )
  const available = state.providers.filter(
    (p) => (p.protocol === 'gemini') === (agent === 'gemini') && matches(p.name, p.baseUrl),
  )
  return (
    <Dialog picker title={'切换 ' + source.name} subtitle={workspaceLabel(state) + '  /  ~/' + source.path}>
      <SearchField
        label="搜索配置、路由组或供应商"
        value={query}
        onChange={(v) => {
          setQuery(v)
          choose('')
        }}
      />
      {!live && <Alert tone="warning">当前工作区已变化或离线，请关闭窗口后重新选择。</Alert>}
      <div className="picker" ref={list}>
        {filtered.length > 0 && (
          <>
            <h3>已保存配置</h3>
            {filtered.map((p) => (
              <button
                type="button"
                className="pick-row"
                disabled={!live}
                key={p.id}
                onClick={() => review({ profileId: p.id })}
              >
                <FileCode2 />
                <span>
                  <strong>{p.name}</strong>
                  <small>{profileTarget(p, state)}</small>
                </span>
                <Badge>{modes[p.mode]}</Badge>
                {status?.profileId === p.id && !status.modified && !status.outdated ? (
                  <Check className="ok" />
                ) : (
                  <ChevronRight />
                )}
              </button>
            ))}
          </>
        )}
        {groups.length > 0 && (
          <>
            <h3>路由组</h3>
            {groups.map((r) => (
              <button
                type="button"
                key={r.id}
                className="pick-row"
                disabled={!live}
                onClick={() => review({ quick: { agent, routeId: r.id } })}
              >
                <Waypoints />
                <span>
                  {r.name}
                  <small>{r.targets.map((t) => t.model).join(' › ')}</small>
                </span>
                <ChevronRight />
              </button>
            ))}
          </>
        )}
        {available.length > 0 && (
          <>
            <h3>从供应商选模型</h3>
            {available.map((p) =>
              chosen === p.id ? (
                <div key={p.id}>
                  <ProviderChoice agent={agent} provider={p} live={live} />
                </div>
              ) : (
                <button
                  type="button"
                  className="pick-row"
                  key={p.id}
                  disabled={!live}
                  onClick={() => choose(p.id)}
                >
                  <Zap />
                  <span>{p.name}</span>
                  <small>{source.protocol === p.protocol ? '直连或网关' : '协议转换'}</small>
                  <ChevronRight />
                </button>
              ),
            )}
          </>
        )}
        {!filtered.length && !groups.length && !available.length && (
          <small className="picker-hint">
            {query ? '没有匹配的配置。' : '导入文件或添加供应商，即可切换 ' + source.name + ' 的配置。'}
          </small>
        )}
        <div className="picker-tools">
          {status?.exists && (
            <button type="button" disabled={!live} onClick={() => open({ kind: 'capture', agent })}>
              <Save />
              保存当前文件
            </button>
          )}
          <button
            type="button"
            onClick={() => open({ kind: 'profile', agent, mode: 'custom', select: live })}
          >
            <FolderOpen />
            导入配置文件
          </button>
          <button type="button" onClick={() => open({ kind: 'provider', protocol: source.protocol })}>
            <CirclePlus />
            添加供应商
          </button>
          <button type="button" onClick={() => open({ kind: 'profile', agent, select: live })}>
            <Settings2 />
            自定义模型与设置
          </button>
        </div>
      </div>
    </Dialog>
  )
}

export function Capture({ agent }: { agent: Agent }) {
  const { state, mutate } = useSession()
  const source = agentInfo[agent]
  const [name, setName] = useState(source.name + ' · ' + state.workspace.name)
  const [auth, setAuth] = useState(false)
  const targetId = useRef(state.workspace.id).current
  const live = state.workspace.online && state.workspace.id === targetId
  return (
    <Dialog
      title="保存当前文件"
      subtitle={workspaceLabel(state)}
      actions={<FormButtons label="保存到配置库" disabled={!live} />}
      onSubmit={() => {
        if (live)
          mutate(
            'profiles/capture',
            { serverId: targetId, agent, name: name.trim(), includeAuth: auth },
            '配置已保存到保险库',
          )
      }}
    >
      {!live && <Alert tone="error">目标已改变或断开，请关闭窗口并重新选择。</Alert>}
      <Field label="配置名称">
        <input required maxLength={80} value={name} onChange={(e) => setName(e.target.value)} />
      </Field>
      <code>~/{source.path}</code>
      {agent === 'gemini' && <small>将保存 .env 和 ~/.gemini/settings.json 中已存在的文件。</small>}
      {agent === 'codex' && (
        <label className="check">
          <input type="checkbox" checked={auth} onChange={(e) => setAuth(e.target.checked)} />
          包含登录文件 ~/.codex/auth.json
        </label>
      )}
      <Alert tone="warning">
        文件可能包含密钥和登录信息。原文将加密保存在本机，切换时会完整覆盖目标文件。
      </Alert>
    </Dialog>
  )
}

export function PresetEditor({ item }: { item?: State['presets'][number] }) {
  const { state, mutate, open } = useSession()
  const [name, setName] = useState(item?.name || '')
  const [picks, setPicks] = useState<Partial<Record<Agent, string>>>(
    () =>
      item?.picks ??
      Object.fromEntries(
        agents.flatMap((a) => {
          const info = state.workspace.agents[a]
          return state.workspace.online && info?.profileId && !info.modified && !info.outdated && !info.error
            ? [[a, info.profileId]]
            : []
        }),
      ),
  )
  const selected = Object.fromEntries(Object.entries(picks).filter(([, v]) => v))
  return (
    <Dialog
      title={item ? '编辑方案' : '保存方案'}
      subtitle="每个 Agent 选择一份配置。留空的 Agent 不会被改动。"
      actions={
        <>
          {item && (
            <IconButton
              className="remove left"
              label="删除方案"
              icon={Trash2}
              onClick={() => open({ kind: 'delete', collection: 'presets', id: item.id, name: item.name })}
            />
          )}
          <FormButtons label="保存方案" disabled={!Object.keys(selected).length} />
        </>
      }
      onSubmit={() =>
        mutate('presets/save', { id: item?.id, name: name.trim(), picks: selected }, '方案已保存')
      }
    >
      <Field label="方案名称">
        <input
          required
          maxLength={80}
          placeholder="例如，日常开发"
          value={name}
          onChange={(e) => setName(e.target.value)}
        />
      </Field>
      {agents.map((a) => (
        <div className="preset-row" key={a}>
          <AgentMark agent={a} />
          <strong>{agentInfo[a].name}</strong>
          <select
            aria-label={agentInfo[a].name + ' 的配置'}
            value={picks[a] || ''}
            onChange={(e) => setPicks({ ...picks, [a]: e.target.value })}
          >
            <option value="">保持不变</option>
            {state.profiles
              .filter((p) => p.agent === a)
              .map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
          </select>
          <IconButton
            label={'新建 ' + agentInfo[a].name + ' 配置'}
            icon={Plus}
            onClick={() => open({ kind: 'profile', agent: a })}
          />
        </div>
      ))}
      {!state.profiles.length && <Alert>还没有已保存配置。点击各行的加号，先为 Agent 创建配置。</Alert>}
    </Dialog>
  )
}
