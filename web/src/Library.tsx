import { useState } from 'react'
import {
  ArrowLeftRight,
  Box,
  Cable,
  Check,
  ChevronRight,
  Copy,
  Eye,
  FileCode2,
  FileUp,
  Network,
  Pencil,
  Plus,
  RadioTower,
  Trash2,
  Waypoints,
} from 'lucide-react'
import {
  agentInfo,
  agents,
  modes,
  profileTarget,
  protocols,
  tunnelNames,
  workspaceLabel,
  type Agent,
  type Server,
} from './api'
import { useSession, type Collection } from './context'
import { ProviderIcon } from './RoutingEditors'
import { AgentMark, Badge, Button, Empty, IconButton, PageTitle, SearchField } from './ui'

function matches(query: string, ...values: string[]) {
  return values.join(' ').toLowerCase().includes(query.trim().toLowerCase())
}

function ResourcesHeader({
  query,
  setQuery,
  count,
  unit,
}: {
  query: string
  setQuery: (value: string) => void
  count: number
  unit: string
}) {
  return (
    <div className="panel-head">
      <h2>
        {unit}
        <Badge>{count}</Badge>
      </h2>
      <SearchField label={'搜索' + unit} value={query} onChange={setQuery} />
    </div>
  )
}

function EditActions({
  collection,
  item,
  edit,
}: {
  collection: Collection
  item: { id: string; name: string }
  edit: () => void
}) {
  const { open } = useSession()
  return (
    <div className="actions">
      <IconButton label={'编辑 ' + item.name} icon={Pencil} onClick={edit} />
      <IconButton
        label={'删除 ' + item.name}
        icon={Trash2}
        className="remove"
        onClick={() => open({ kind: 'delete', id: item.id, name: item.name, collection })}
      />
    </div>
  )
}

export function TunnelStatus({ server }: { server: Server }) {
  return (
    <Badge
      tone={
        server.tunnel === 'online'
          ? 'good'
          : server.tunnel === 'off'
            ? 'neutral'
            : server.tunnel === 'error'
              ? 'red'
              : 'amber'
      }
    >
      <Cable />
      隧道{tunnelNames[server.tunnel]}
    </Badge>
  )
}

export function TunnelToggle({ server }: { server: Server }) {
  const { busy, mutate, open } = useSession()
  return server.tunnel !== 'off' ? (
    <Button variant="ghost" disabled={!!busy} onClick={() => open({ kind: 'stopTunnel', item: server })}>
      关闭隧道
    </Button>
  ) : (
    <Button
      variant="ghost"
      disabled={!!busy}
      onClick={() => mutate('servers/tunnel', { id: server.id, enabled: true }, '已请求开启隧道')}
    >
      开启隧道
    </Button>
  )
}

export function Profiles() {
  const { state, open, review } = useSession()
  const [query, setQuery] = useState('')
  const [agent, setAgent] = useState<Agent | ''>('')
  const filtered = state.profiles.filter(
    (p) =>
      (!agent || p.agent === agent) &&
      matches(query, p.name, agentInfo[p.agent].name, profileTarget(p, state)),
  )
  return (
    <>
      <PageTitle title="配置库" subtitle={'切换目标 · ' + workspaceLabel(state)}>
        <Button
          icon={FileUp}
          onClick={() => open({ kind: 'profile', mode: 'custom', agent: agent || undefined })}
        >
          导入文件
        </Button>
        <Button
          variant="primary"
          icon={Plus}
          onClick={() => open({ kind: 'profile', agent: agent || undefined })}
        >
          新建配置
        </Button>
      </PageTitle>
      <section className="panel">
        {!state.profiles.length ? (
          <Empty
            title="还没有已保存的配置"
            icon={FileCode2}
            description="导入自己的文件，或通过供应商和路由组生成配置。切换前可以预览改动。"
          >
            <Button icon={RadioTower} onClick={() => open({ kind: 'profile', mode: 'gateway' })}>
              使用网关路由
            </Button>
          </Empty>
        ) : (
          <>
            <div className="panel-head">
              <div className="filter-row">
                <button aria-pressed={!agent} onClick={() => setAgent('')}>
                  全部
                </button>
                {agents.map((a) => (
                  <button key={a} aria-pressed={agent === a} onClick={() => setAgent(a)}>
                    {agentInfo[a].name}
                  </button>
                ))}
              </div>
              <SearchField label="搜索配置" value={query} onChange={setQuery} />
            </div>
            {filtered.map((p) => {
              const seen = state.workspace.agents[p.agent]
              const matched = seen?.profileId === p.id
              const active =
                matched && state.workspace.online && !seen?.outdated && !seen?.modified && !seen?.error
              return (
                <article key={p.id} className={'resource spread' + (active ? ' current' : '')}>
                  <div className="row-title">
                    <AgentMark agent={p.agent} />
                    <div>
                      <h3>{p.name}</h3>
                      <small>
                        {agentInfo[p.agent].name} · {profileTarget(p, state)}
                      </small>
                    </div>
                  </div>
                  <div className="actions">
                    <Badge>{modes[p.mode]}</Badge>
                    {active ? (
                      <Badge tone="good">
                        <Check />
                        使用中
                      </Badge>
                    ) : (
                      <Button
                        icon={ArrowLeftRight}
                        disabled={!state.workspace.online}
                        onClick={() => review({ profileId: p.id })}
                      >
                        {matched ? '重新应用' : '切换'}
                      </Button>
                    )}
                    <IconButton
                      icon={Eye}
                      disabled={!state.workspace.online}
                      label={'预览 ' + p.name}
                      onClick={() => review({ profileId: p.id }, true)}
                    />
                    <IconButton
                      icon={Copy}
                      label={'复制 ' + p.name}
                      onClick={() => open({ kind: 'profile', item: p, duplicate: true })}
                    />
                    <EditActions
                      collection="profiles"
                      item={p}
                      edit={() => open({ kind: 'profile', item: p })}
                    />
                  </div>
                </article>
              )
            })}
            {!filtered.length && <p className="empty-row">未找到匹配的配置</p>}
          </>
        )}
      </section>
    </>
  )
}

export function Providers() {
  const { state, open } = useSession()
  const [query, setQuery] = useState('')
  const filtered = state.providers.filter((p) => matches(query, p.name, p.baseUrl, protocols[p.protocol]))
  const create = () => open({ kind: 'provider' })
  return (
    <>
      <PageTitle title="供应商" subtitle="配置上游 API 服务，供直连配置和网关路由使用。">
        <Button variant="primary" icon={Plus} onClick={create}>
          添加供应商
        </Button>
      </PageTitle>
      <section className="panel">
        {!state.providers.length ? (
          <Empty
            title="添加你的模型服务"
            icon={Box}
            description="支持 OpenAI Responses、Chat Completions、Anthropic Messages 和 Gemini API。"
          >
            <Button icon={Plus} onClick={create}>
              连接第一个 API
            </Button>
          </Empty>
        ) : (
          <>
            <ResourcesHeader
              query={query}
              setQuery={setQuery}
              count={state.providers.length}
              unit="供应商列表"
            />
            {filtered.map((p) => (
              <article key={p.id} className="resource">
                <div className="spread">
                  <div className="row-title">
                    <span className="row-icon">
                      <ProviderIcon baseUrl={p.baseUrl} />
                    </span>
                    <div>
                      <h3>{p.name}</h3>
                      <code>{p.baseUrl}</code>
                    </div>
                  </div>
                  <div className="actions">
                    <Button
                      variant="ghost"
                      onClick={() =>
                        open({
                          kind: 'profile',
                          mode: 'direct',
                          agent: agents.find((a) => agentInfo[a].protocol === p.protocol),
                          providerId: p.id,
                        })
                      }
                    >
                      新建配置
                      <ChevronRight />
                    </Button>
                    <EditActions
                      collection="providers"
                      item={p}
                      edit={() => open({ kind: 'provider', item: p })}
                    />
                  </div>
                </div>
                <div className="tags">
                  <Badge tone="indigo">{protocols[p.protocol]}</Badge>
                  <Badge>{p.hasKey ? '已保存密钥' : '未配置密钥'}</Badge>
                  <Badge>
                    {state.routes.filter((r) => r.targets.some((t) => t.providerId === p.id)).length} 个路由组
                  </Badge>
                </div>
              </article>
            ))}
            {!filtered.length && <p className="empty-row">未找到匹配的供应商</p>}
          </>
        )}
      </section>
    </>
  )
}

export function Routes() {
  const { state, open } = useSession()
  const create = () => open({ kind: 'route' })
  return (
    <>
      <PageTitle title="路由组" subtitle="一个别名连接多个模型，路由更新对新请求立即生效。">
        <Button variant="primary" icon={Plus} onClick={create}>
          创建路由组
        </Button>
      </PageTitle>
      {!state.routes.length && (
        <section className="panel">
          <Empty
            title="为模型配置备用线路"
            description="按优先级自动故障转移，或轮询分配请求。每个目标可以使用独立的供应商和模型。"
            icon={Waypoints}
          >
            <Button icon={Plus} onClick={create}>
              创建第一个路由组
            </Button>
          </Empty>
        </section>
      )}
      {state.routes.map((r) => (
        <section key={r.id} className="panel">
          <div className="panel-head">
            <h2>
              <Network />
              {r.name}
              <Badge tone="indigo">{r.strategy === 'priority' ? '优先级故障转移' : '轮询'}</Badge>
            </h2>
            <div className="actions">
              <Button
                variant="ghost"
                onClick={() =>
                  open({
                    kind: 'profile',
                    mode: 'gateway',
                    agent:
                      state.providers.find((p) => p.id === r.targets[0]?.providerId)?.protocol === 'gemini'
                        ? 'gemini'
                        : 'claude',
                    routeId: r.id,
                  })
                }
              >
                新建配置
                <ChevronRight />
              </Button>
              <EditActions collection="routes" item={r} edit={() => open({ kind: 'route', item: r })} />
            </div>
          </div>
          <div className="routes-list">
            {r.targets.map((target, index) => {
              const provider = state.providers.find((p) => p.id === target.providerId)
              const cooldown = state.stats.cooldowns.find(
                (c) => c.providerId === target.providerId && c.model === target.model,
              )
              return (
                <div key={index} className="spread">
                  <div className="row-title">
                    <span className="route-index">{index + 1}</span>
                    <div>
                      <strong>{target.model}</strong>
                      <small>
                        {provider?.name} · {provider && protocols[provider.protocol]}
                      </small>
                    </div>
                  </div>
                  {cooldown && <Badge tone="amber">冷却 {Math.ceil(cooldown.seconds)} 秒</Badge>}
                </div>
              )
            })}
          </div>
        </section>
      ))}
    </>
  )
}
