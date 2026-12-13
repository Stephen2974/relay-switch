import { useState } from 'react'
import {
  ArrowRight, Check, ChevronRight, CloudUpload, FileCode2, FileDiff, History as Clock,
  Plus, RadioTower, RotateCcw, Server as ServerIcon, ShieldCheck, Unplug,
} from 'lucide-react'
import { agentInfo, formatTime, modes, profileTarget, request, type Preview, type Profile, type Server } from './api'
import { useSession } from './context'
import { AgentMark, Alert, Badge, Button, Dialog, FormButtons, PageTitle, SearchField } from './ui'
import { MiniNode } from './Artwork'

export function checkEndpoint(server: Server) {
  const host = server.host.includes(':') ? '[' + server.host + ']' : server.host
  return server.username + '@' + host + ':' + server.port
}
export function SelectDialog({ resource }: { resource: 'server' | 'profile' }) {
  const { state, selectedProfile, selectedServer, selectProfile, selectServer, replace, close } = useSession()
  const [query, setQuery] = useState('')
  const server = resource === 'server'
  const options = server ? state.servers : state.profiles
  const value = server ? selectedServer?.id : selectedProfile?.id
  const filtered = options.filter(option =>
    (option.name + ' ' + ('host' in option ? checkEndpoint(option) : agentInfo[option.agent].name + ' ' + profileTarget(option, state)))
      .toLowerCase().includes(query.trim().toLowerCase()))
  return <Dialog title={server ? '选择目标服务器' : '选择配置文件'}
    actions={<Button variant="text" icon={Plus} onClick={() => replace({ kind: resource, select: true })}>
      {server ? '添加服务器' : '新建配置文件'}
    </Button>}>
    <SearchField label={server ? '搜索名称、用户名或地址' : '搜索名称、Agent 或模型'} value={query} onChange={setQuery} />
    <div className="picker">
      {filtered.map(option => <button type="button" key={option.id} aria-pressed={option.id === value} onClick={() => {
        if (server) selectServer(option.id)
        else selectProfile(option.id)
        close()
      }}>
        {'host' in option ? <ServerIcon /> : <AgentMark agent={option.agent} />}
        <span><strong>{option.name}</strong>
          <small>{'host' in option ? checkEndpoint(option) : agentInfo[option.agent].name + ' · ' + modes[option.mode] + ' · ' + profileTarget(option, state)}</small>
        </span>
        {option.id === value && <Check />}
      </button>)}
      {!filtered.length && <p className="empty-row">未找到匹配项</p>}
    </div>
  </Dialog>
}

export function PreviewDialog({ server, profile, preview }: { server: Server, profile: Profile, preview: Preview }) {
  const { mutate, close } = useSession()
  const [index, setIndex] = useState(0)
  const [confirmed, setConfirmed] = useState(false)
  const file = preview.files[index]
  const changed = preview.files.filter(f => f.changed).length
  return <Dialog wide title="预览远端变更"
    subtitle={profile.name + ' → ' + server.name + ' · ' + checkEndpoint(server)}
    onSubmit={() => {
      if (confirmed) mutate('deploy', { previewId: preview.previewId }, '配置已部署，请在远端重新启动 Agent', close)
    }} actions={<FormButtons label="确认部署" icon={CloudUpload} disabled={!confirmed || !changed} />}>
    {preview.warnings.map((warning, i) => <Alert key={i} tone="warning">{warning}</Alert>)}
    <div className="file-tabs">
      {preview.files.map((f, i) => <button key={f.path} type="button" aria-pressed={i === index} onClick={() => setIndex(i)}>
        <code>{f.path}</code>
        <Badge tone={f.changed ? 'indigo' : 'neutral'}>{f.changed ? f.before == null ? '新增' : '修改' : '无变化'}</Badge>
      </button>)}
    </div>
    {file && <div className="compare">
      <section><h4>远端现有内容</h4><pre>{file.before ?? '（文件不存在）'}</pre></section>
      <section><h4>部署后</h4><pre>{file.after ?? '（无内容）'}</pre></section>
    </div>}
    <small className="inline"><ShieldCheck />预览已隐藏敏感值，结构相同的文件也可能有密钥变更。</small>
    {changed > 0 ? <label className="check"><input type="checkbox" checked={confirmed}
      onChange={e => setConfirmed(e.target.checked)} />确认在 {server.name} 写入 {changed} 个文件，写入前会自动备份。</label>
      : <Alert>文件内容一致，无需写入。</Alert>}
  </Dialog>
}

export function HistoryPanel({ full = false }: { full?: boolean }) {
  const { state, open, navigate } = useSession()
  const [filter, setFilter] = useState('')
  const serverNames = new Map(state.servers.map(s => [s.id, s.name]))
  const list = full ? state.history.filter(h => !filter || h.serverId === filter) : state.history.slice(0, 5)
  return <section className="panel history">
    <div className="panel-head">
      <h2><Clock />{full ? '部署记录' : '最近部署'}</h2>
      {full ? <select value={filter} aria-label="按服务器筛选" onChange={e => setFilter(e.target.value)}>
        <option value="">全部服务器</option>
        {state.servers.map(s => <option value={s.id} key={s.id}>{s.name}</option>)}
      </select> : state.history.length > 0 && <Button variant="text" onClick={() => navigate('history')}>查看全部 <ChevronRight /></Button>}
    </div>
    {list.length ? <div className="table-wrap"><table>
      <thead><tr><th>配置文件</th><th>服务器</th><th>操作</th><th>时间</th><th>恢复</th></tr></thead>
      <tbody>{list.map(h => <tr key={h.id}>
        <td><div className="row-title" title={h.paths.join(' · ')}><AgentMark agent={h.agent} />
          <div><strong>{h.profileName}</strong><small>{agentInfo[h.agent].name}</small></div></div></td>
        <td>{serverNames.get(h.serverId) ?? h.serverName}
          {serverNames.has(h.serverId) && serverNames.get(h.serverId) !== h.serverName && <small>原名 {h.serverName}</small>}
        </td>
        <td>{h.action === 'deploy' ? <Badge tone="good">部署</Badge> : <Badge>回滚</Badge>}</td>
        <td className="time">{formatTime(h.time)}</td>
        <td>{h.canRollback ? <Button className="small" icon={RotateCcw} onClick={() => open({ kind: 'rollback', item: h })}>回滚</Button> : '—'}</td>
      </tr>)}</tbody>
    </table></div> : <div className="empty-line"><Clock /><div>
      <strong>还没有部署记录</strong><small>部署成功后，可以在这里查看变更并回滚。</small>
    </div></div>}
  </section>
}

export function Deployment() {
  const { state, selectedServer: server, selectedProfile: profile, open, busy, mutate, run } = useSession()
  const canPreview = server && profile && !state.pending
  const choose = (resource: 'server' | 'profile') => {
    if ((resource === 'server' ? state.servers : state.profiles).length) open({ kind: 'select', resource })
    else open({ kind: resource, select: true })
  }
  const preview = () => {
    if (!canPreview) return
    void run('读取远端配置中', async () => {
      const data = await request<Preview>('preview', { serverId: server.id, profileId: profile.id })
      open({ kind: 'preview', preview: data, server, profile })
    })
  }
  const checking = busy === '正在测试连接'
  return <>
    <PageTitle title="远程部署" subtitle="选择服务器和配置文件，预览变更后通过 SSH 写入。" />
    <section className="deployment panel">
      <div className="deploy-grid">
        <section>
          <div className="step-line"><span>01</span>目标服务器</div>
          <div className="stage">
            <MiniNode type="server" />
            <h2>{server?.name || (state.servers.length ? '选择服务器' : '添加第一台服务器')}</h2>
            <p>{server ? checkEndpoint(server) : '使用 SSH 连接远端主机'}</p>
            <div className="actions">
              <Button icon={state.servers.length ? ServerIcon : Plus} onClick={() => choose('server')}>
                {server ? '切换服务器' : state.servers.length ? '选择服务器' : '添加服务器'}
              </Button>
              {server && <Button variant="text" icon={server.connected ? Check : Unplug} loading={checking} disabled={!!busy}
                onClick={() => mutate('servers/check', { id: server.id }, 'SSH 与 SFTP 连接正常', () => {})}>
                {server.connected ? '重新测试' : '测试连接'}
              </Button>}
            </div>
          </div>
        </section>
        <div className="link-arrow" aria-hidden="true"><ArrowRight /></div>
        <section>
          <div className="step-line"><span>02</span>配置文件</div>
          <div className="stage">
            <MiniNode type="file" />
            <h2>{profile?.name || (state.profiles.length ? '选择配置文件' : '准备 Agent 配置')}</h2>
            <p>{profile ? agentInfo[profile.agent].name + ' · ' + modes[profile.mode] : '导入已有文件，或指定模型与路由'}</p>
            <div className="actions">
              <Button icon={state.profiles.length ? FileCode2 : Plus} onClick={() => choose('profile')}>
                {profile ? '切换配置' : state.profiles.length ? '选择配置文件' : '新建配置文件'}
              </Button>
              {profile && <Button variant="text" onClick={() => open({ kind: 'profile', item: profile })}>编辑</Button>}
            </div>
          </div>
        </section>
      </div>
      <div className="deploy-foot">
        <div className="inline">
          {profile?.mode === 'gateway' ? <RadioTower /> : <ShieldCheck />}
          <span>{canPreview ? profile.mode === 'gateway' ? '将自动开启 SSH 反向隧道 · ' + profileTarget(profile, state)
            : profile.mode === 'direct' ? '直连模型 · ' + profileTarget(profile, state)
            : '将完整替换 ~/' + agentInfo[profile.agent].path : '预览不会写入文件，部署前自动备份。'}</span>
        </div>
        <Button variant="primary" icon={FileDiff} disabled={!canPreview || !!busy} loading={busy === '读取远端配置中'}
          onClick={preview}>{busy === '读取远端配置中' ? busy : '预览变更'}</Button>
      </div>
    </section>
    <HistoryPanel />
  </>
}
