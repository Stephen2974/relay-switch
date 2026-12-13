import { useState } from 'react'
import {
  ArrowRight, Box, Cable, FileCode2, FileUp, Network, Pencil, PlugZap, Plus, RadioTower,
  Server as ServerIcon, Trash2, Waypoints,
} from 'lucide-react'
import { agentInfo, modes, profileTarget, protocols, tunnelNames, type Agent, type Server } from './api'
import { useSession, type Collection } from './context'
import { checkEndpoint } from './Deploy'
import { AgentMark, Badge, Button, Empty, IconButton, PageTitle, SearchField } from './ui'

function matches(query: string, ...values: string[]) {
  return values.join(' ').toLowerCase().includes(query.trim().toLowerCase())
}

function ResourcesHeader({ query, setQuery, count, unit }: {
  query: string, setQuery: (value: string) => void, count: number, unit: string
}) {
  return <div className="panel-head">
    <h2>{unit}<Badge>{count}</Badge></h2>
    <SearchField label={'搜索' + unit} value={query} onChange={setQuery} />
  </div>
}

function EditActions({ collection, item, edit }: {
  collection: Collection, item: { id: string, name: string }, edit: () => void
}) {
  const { open } = useSession()
  return <div className="actions">
    <IconButton label={'编辑 ' + item.name} icon={Pencil} onClick={edit} />
    <IconButton label={'删除 ' + item.name} icon={Trash2} className="remove"
      onClick={() => open({ kind: 'delete', id: item.id, name: item.name, collection })} />
  </div>
}

export function TunnelStatus({ server }: { server: Server }) {
  return <Badge tone={server.tunnel === 'online' ? 'good' : server.tunnel === 'off' ? 'neutral' :
    server.tunnel === 'error' ? 'red' : 'amber'}><Cable />隧道{tunnelNames[server.tunnel]}</Badge>
}

export function TunnelToggle({ server }: { server: Server }) {
  const { busy, mutate, open } = useSession()
  return server.tunnel !== 'off' ?
    <Button variant="ghost" disabled={!!busy} onClick={() => open({kind: 'stopTunnel', item: server})}>关闭隧道</Button>
    : <Button variant="ghost" disabled={!!busy}
      onClick={() => mutate('servers/tunnel', {id: server.id, enabled: true}, '已请求开启隧道')}>开启隧道</Button>
}

export function Servers() {
  const { state, open, busy, selectServer, mutate, navigate } = useSession()
  const [query, setQuery] = useState('')
  const filtered = state.servers.filter(s => matches(query, s.name, s.host, s.username))
  const create = () => open({kind: 'server'})
  return <>
    <PageTitle title="服务器" subtitle="管理 SSH 连接、反向隧道和每台主机最近部署的配置。">
      <Button variant="primary" icon={Plus} onClick={create}>添加服务器</Button>
    </PageTitle>
    <section className="panel">
      {!state.servers.length ? <Empty title="还没有连接目标" icon={ServerIcon}
        description="添加可通过 SSH 登录的主机。支持 SSH Agent、本机私钥文件和密码认证。">
        <Button icon={Plus} onClick={create}>添加第一台服务器</Button>
      </Empty> : <>
        <ResourcesHeader query={query} setQuery={setQuery} count={state.servers.length} unit="主机列表" />
        {filtered.map(s => <article className="resource" key={s.id}>
          <div className="spread">
            <div className="row-title">
              <span className="row-icon"><ServerIcon /></span>
              <div><h3>{s.name}</h3><code>{checkEndpoint(s)}</code></div>
            </div>
            <EditActions collection="servers" item={s} edit={() => open({ kind: 'server', item: s })} />
          </div>
          <div className="tags">
            <Badge tone={s.connected ? 'good' : 'neutral'}>{s.connected ? '连接测试通过' : '未验证连接'}</Badge>
            <Badge>{{agent: 'SSH Agent', key: '私钥', password: '密码'}[s.auth]}</Badge>
            <TunnelStatus server={s} />
            {Object.entries(s.active).map(([agent, id]) => <Badge tone="indigo" key={agent}>
              {agentInfo[agent as Agent].name} · {state.profiles.find(p => p.id === id)?.name || '未知配置'}
            </Badge>)}
          </div>
          <div className="spread resource-actions">
            <div className="actions">
              <Button icon={PlugZap} disabled={!!busy}
                onClick={() => mutate('servers/check', {id: s.id}, 'SSH 与 SFTP 连接正常')}>测试连接</Button>
              <TunnelToggle server={s} />
            </div>
            <Button variant="text" onClick={() => { selectServer(s.id); navigate('deploy') }}>部署到此处 <ArrowRight /></Button>
          </div>
        </article>)}
        {!filtered.length && <p className="empty-row">未找到匹配的主机</p>}
      </>}
    </section>
  </>
}

export function Profiles() {
  const { state, open, selectProfile, navigate } = useSession()
  const [query, setQuery] = useState('')
  const filtered = state.profiles.filter(p => matches(query, p.name, agentInfo[p.agent].name, modes[p.mode], profileTarget(p, state)))
  return <>
    <PageTitle title="配置文件" subtitle="管理 Claude Code、Codex、OpenCode 和 Gemini CLI 的可复用配置。">
      <Button icon={FileUp} onClick={() => open({ kind: 'profile', mode: 'custom' })}>导入文件</Button>
      <Button variant="primary" icon={Plus} onClick={() => open({kind: 'profile', mode: 'direct'})}>新建配置</Button>
    </PageTitle>
    <section className="panel">
      {!state.profiles.length ? <Empty title="从自己的配置文件开始" icon={FileCode2}
        description="可以直接导入已有配置，也可以绑定供应商或网关路由，自动生成配置。">
        <Button icon={RadioTower} onClick={() => open({ kind: 'profile', mode: 'gateway' })}>使用网关路由</Button>
      </Empty> : <>
        <ResourcesHeader query={query} setQuery={setQuery} count={state.profiles.length} unit="配置列表" />
        {filtered.map(p => <article key={p.id} className="resource">
          <div className="spread">
            <div className="row-title">
              <AgentMark agent={p.agent} />
              <div><h3>{p.name}</h3><small>{agentInfo[p.agent].name} · {profileTarget(p, state)}</small></div>
            </div>
            <EditActions collection="profiles" item={p} edit={() => open({ kind: 'profile', item: p })} />
          </div>
          <div className="spread">
            <div className="tags">
              <Badge tone={p.mode === 'gateway' ? 'indigo' : 'neutral'}>{modes[p.mode]}</Badge>
              <Badge>{state.servers.filter(s => s.active[p.agent] === p.id).length} 台服务器</Badge>
            </div>
            <Button variant="text" onClick={() => { selectProfile(p.id); navigate('deploy') }}>部署此配置 <ArrowRight /></Button>
          </div>
        </article>)}
        {!filtered.length && <p className="empty-row">未找到匹配的配置</p>}
      </>}
    </section>
  </>
}

export function Providers() {
  const { state, open } = useSession()
  const [query, setQuery] = useState('')
  const filtered = state.providers.filter(p => matches(query, p.name, p.baseUrl, protocols[p.protocol]))
  const create = () => open({ kind: 'provider' })
  return <>
    <PageTitle title="供应商" subtitle="配置上游 API 服务，供直连配置和网关路由使用。">
      <Button variant="primary" icon={Plus} onClick={create}>添加供应商</Button>
    </PageTitle>
    <section className="panel">
      {!state.providers.length ? <Empty title="添加你的模型服务" icon={Box}
        description="支持 OpenAI Responses、Chat Completions、Anthropic Messages 和 Gemini API。">
        <Button icon={Plus} onClick={create}>连接第一个 API</Button>
      </Empty> : <>
        <ResourcesHeader query={query} setQuery={setQuery} count={state.providers.length} unit="供应商列表" />
        {filtered.map(p => <article key={p.id} className="resource">
          <div className="spread">
            <div className="row-title">
              <span className="row-icon"><Box /></span>
              <div><h3>{p.name}</h3><code>{p.baseUrl}</code></div>
            </div>
            <EditActions collection="providers" item={p} edit={() => open({ kind: 'provider', item: p })} />
          </div>
          <div className="tags">
            <Badge tone="indigo">{protocols[p.protocol]}</Badge>
            <Badge>{p.hasKey ? '已保存密钥' : '未配置密钥'}</Badge>
            <Badge>{state.routes.filter(r => r.targets.some(t => t.providerId === p.id)).length} 个路由组</Badge>
          </div>
        </article>)}
        {!filtered.length && <p className="empty-row">未找到匹配的供应商</p>}
      </>}
    </section>
  </>
}

export function Routes() {
  const { state, open } = useSession()
  const create = () => open({ kind: 'route' })
  return <>
    <PageTitle title="路由组" subtitle="一个别名连接多个模型，路由更新对新请求立即生效。">
      <Button variant="primary" icon={Plus} onClick={create}>创建路由组</Button>
    </PageTitle>
    {!state.routes.length && <section className="panel">
      <Empty title="为模型配置备用线路" description="按优先级自动故障转移，或轮询分配请求。每个目标可以使用独立的供应商和模型。" icon={Waypoints}>
        <Button icon={Plus} onClick={create}>创建第一个路由组</Button>
      </Empty>
    </section>}
    {state.routes.map(r => <section key={r.id} className="panel">
      <div className="panel-head">
        <h2><Network />{r.name}<Badge tone="indigo">{r.strategy === 'priority' ? '优先级故障转移' : '轮询'}</Badge></h2>
        <EditActions collection="routes" item={r} edit={() => open({ kind: 'route', item: r })} />
      </div>
      <div className="routes-list">
        {r.targets.map((target, index) => {
          const provider = state.providers.find(p => p.id === target.providerId)
          const cooldown = state.stats.cooldowns.find(c => c.providerId === target.providerId && c.model === target.model)
          return <div key={index} className="spread">
            <div className="row-title">
              <span className="route-index">{index + 1}</span>
              <div><strong>{target.model}</strong><small>{provider?.name} · {provider && protocols[provider.protocol]}</small></div>
            </div>
            {cooldown && <Badge tone="amber">冷却 {Math.ceil(cooldown.seconds)} 秒</Badge>}
          </div>
        })}
      </div>
    </section>)}
  </>
}
