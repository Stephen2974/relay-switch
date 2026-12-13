import { useCallback, useEffect, useRef, useState } from 'react'
import {
  Box, Cable, CheckCircle2, ChevronRight, FileCode2, History, LoaderCircle, LockKeyhole,
  Menu, Monitor, Network, RadioTower, RefreshCw, Rocket, Server, ShieldCheck, X, type LucideIcon,
} from 'lucide-react'
import { ApiError, request, type State } from './api'
import { SessionContext, useSession, type DialogSpec, type Page, type Session } from './context'
import { Alert, Brand, Button, Dialog, FormButtons, IconButton, PageTitle } from './ui'
import { checkEndpoint, Deployment, HistoryPanel, PreviewDialog, SelectDialog } from './Deploy'
import { Gateway, KeyDialog, TokenDialog } from './Gateway'
import { Profiles, Providers, Routes, Servers } from './Library'
import { ProfileEditor } from './ProfileEditor'
import { ProviderEditor, RouteEditor } from './RoutingEditors'
import { ServerEditor } from './ServerEditor'
import { Vault } from './Vault'

const nav: { heading: string, items: { page: Page, name: string, icon: LucideIcon }[] }[] = [
  {heading: '工作区', items: [
    {page: 'deploy', name: '远程部署', icon: Rocket},
    {page: 'servers', name: '服务器', icon: Server},
    {page: 'profiles', name: '配置文件', icon: FileCode2},
    {page: 'history', name: '部署历史', icon: History},
  ]},
  {heading: '模型网关', items: [
    {page: 'providers', name: '供应商', icon: Box},
    {page: 'routes', name: '路由组', icon: Network},
    {page: 'gateway', name: '本地网关', icon: RadioTower},
  ]},
]
const progress: Record<string, string> = {
  'servers/check': '正在测试连接', 'servers/tunnel': '正在更新隧道',
  'deploy': '正在部署', rollback: '正在回滚', recover: '正在处理', lock: '正在锁定',
}

function Modal({ spec }: { spec: DialogSpec }) {
  const { state, mutate } = useSession()
  switch (spec.kind) {
    case 'server': return <ServerEditor {...spec} />
    case 'profile': return <ProfileEditor {...spec} />
    case 'provider': return <ProviderEditor {...spec} />
    case 'route': return <RouteEditor {...spec} />
    case 'select': return <SelectDialog {...spec} />
    case 'preview': return <PreviewDialog {...spec} />
    case 'key': return <KeyDialog />
    case 'token': return <TokenDialog {...spec} />
    case 'rollback': {
      const server = state.servers.find(s => s.id === spec.item.serverId)
      const available = server && state.history.some(h => h.id === spec.item.id && h.canRollback)
      return <Dialog title="回滚部署" actions={<FormButtons danger label="确认回滚" disabled={!available} />}
        onSubmit={() => { if (available) mutate('rollback', {id: spec.item.id}, '已恢复部署前的配置，请重新启动 Agent') }}>
        {available ? <>
          <p>将 <strong>{server.name}</strong> 恢复到部署「{spec.item.profileName}」之前的状态。</p>
          <code>{checkEndpoint(server)}</code>
          {server.name !== spec.item.serverName && <small>部署时此服务器名为「{spec.item.serverName}」。</small>}
        </> : <Alert tone="error">此记录已无法回滚，请刷新部署历史。</Alert>}
        <Alert tone="warning">回滚会还原原有文件并移除此部署新建的文件。若检测到远端内容已变化，操作将中止。</Alert>
        {spec.item.paths.map(path => <code key={path}>{path}</code>)}
      </Dialog>
    }
    case 'delete': {
      const revoke = spec.collection === 'keys'
      return <Dialog title={revoke ? '撤销网关密钥' : '删除记录'} actions={<FormButtons danger label={revoke ? '确认撤销' : '确认删除'} />}
        onSubmit={() => mutate(spec.collection + '/delete', {id: spec.id}, revoke ? '网关密钥已撤销' : '已删除')}>
        <p>确定{revoke ? '撤销' : '删除'}「{spec.name}」吗？此操作无法撤销。</p>
        {spec.collection === 'servers' && <Alert tone="warning">同时删除本机上的该主机备份和部署历史、撤销关联网关密钥并关闭隧道。已下发的远端文件会保留，如需恢复请先回滚。</Alert>}
        {revoke && <Alert tone="warning">使用此密钥的应用将无法再发起网关请求。</Alert>}
      </Dialog>
    }
    case 'stopTunnel':
      return <Dialog title="关闭反向隧道" actions={<FormButtons danger label="关闭隧道" />}
        onSubmit={() => mutate('servers/tunnel', {id: spec.item.id, enabled: false}, '隧道已关闭')}>
        <p>关闭后，{spec.item.name} 上使用此隧道的 Agent 将失去网关连接。</p>
      </Dialog>
    case 'discard':
      return <Dialog title="放弃中断记录" actions={<FormButtons danger label="确认放弃" />}
        onSubmit={() => mutate('recover', {discard: true}, '已放弃中断记录')}>
        <Alert tone="warning">将删除此次中断的恢复记录，远端文件保持现状，可能存在未完成的写入。请先确认已手动处理远端配置。</Alert>
      </Dialog>
    case 'lock':
      return <Dialog title="锁定本地保险库" actions={<FormButtons label="锁定保险库" icon={LockKeyhole} />}
        onSubmit={() => mutate('lock', {}, '')}>
        <p>锁定会退出全部会话，停止网关转发并关闭 SSH 隧道。重新解锁后，将尝试恢复已开启的隧道。直连配置不受影响。</p>
      </Dialog>
  }
}

function Recovery() {
  const { state: {pending, servers}, busy, open, mutate } = useSession()
  if (!pending) return null
  const server = servers.find(item => item.id === pending.serverId)
  return <Alert tone="warning">
    <strong>检测到中断的部署 · {server?.name ?? '无法定位服务器'} / {pending.profileName}</strong>
    {server && <p><code>{checkEndpoint(server)}</code></p>}
    <p>其他变更已暂停。Relay 会核对远端内容，匹配后恢复备份。若文件已被另行修改，请先在服务器上手动处理。</p>
    <p>{pending.paths.join(' · ')}</p>
    <div className="actions">
      <Button disabled={!!busy || !server} onClick={() => mutate('recover', {}, '中断的部署已恢复')}>检查并恢复</Button>
      {server && <>
        <Button disabled={!!busy} onClick={() => open({ kind: 'server', item: server })}>更新 SSH 凭据</Button>
        <Button disabled={!!busy} onClick={() => mutate('servers/check', { id: server.id }, 'SSH 与 SFTP 连接正常')}>测试连接</Button>
      </>}
      <Button disabled={!!busy} variant="ghost" onClick={() => open({kind: 'discard'})}>放弃记录</Button>
    </div>
  </Alert>
}

function Workspace({ page, offline, dialogs, refresh, message, clearError }: {
  page: Page, offline: boolean, dialogs: DialogSpec[], refresh: () => void, message: string, clearError: () => void
}) {
  const { state, busy, error, navigate, open } = useSession()
  const [menu, setMenu] = useState(false)
  const group = nav.find(g => g.items.some(i => i.page === page))!
  const name = group.items.find(i => i.page === page)!.name
  const go = (p: Page) => { setMenu(false); navigate(p) }
  useEffect(() => {
    document.title = name + ' · Relay'
    window.scrollTo?.(0, 0)
  }, [name])
  useEffect(() => {
    if (!menu) return
    const escape = (event: KeyboardEvent) => { if (event.key === 'Escape') setMenu(false) }
    document.addEventListener('keydown', escape)
    return () => document.removeEventListener('keydown', escape)
  }, [menu])
  const counts = {servers: state.servers.length, profiles: state.profiles.length, providers: state.providers.length, routes: state.routes.length}
  return <div className="workspace">
    {menu && <button className="menu-shade" aria-label="收起侧栏" onClick={() => setMenu(false)} />}
    <aside className={menu ? 'rail shown' : 'rail'}>
      <div className="rail-title"><Brand /><IconButton className="menu-toggle" icon={X} label="关闭导航" onClick={() => setMenu(false)} /></div>
      <nav aria-label="主导航">
        {nav.map(g => <div key={g.heading} className="nav-group">
          <h2>{g.heading}</h2>
          {g.items.map(({page: p, name: text, icon: Icon}) => <button key={p} onClick={() => go(p)}
            aria-current={p === page ? 'page' : undefined}>
            <Icon />{text}
            {p in counts && <span>{counts[p as keyof typeof counts]}</span>}
          </button>)}
        </div>)}
      </nav>
      <div className="rail-bottom">
        <button className="rail-status" onClick={() => go('gateway')}>
          <span><span className={offline ? 'dot offline' : 'dot'} />{offline ? '本地服务离线' : '本地网关'}</span>
          <code>127.0.0.1:{state.gatewayPort}</code>
          <span><Cable />{state.servers.filter(s => s.tunnel === 'online').length} 条在线隧道</span>
        </button>
        <Button variant="ghost" icon={LockKeyhole} disabled={!!busy} onClick={() => { setMenu(false); open({kind: 'lock'}) }}>锁定保险库</Button>
      </div>
    </aside>
    <main className="main">
      <div className="toolbar">
        <div className="crumb"><IconButton className="menu-toggle" label="打开导航" icon={Menu} onClick={() => setMenu(true)} />
          <Monitor className="desktop-icon" /><span>{group.heading}</span><ChevronRight /><strong>{name}</strong></div>
        <div className="actions">
          {busy && !dialogs.length && <small className="inline" role="status"><LoaderCircle className="spin" />{busy}</small>}
          <span className="unlocked"><ShieldCheck />本地保险库已解锁</span>
          <IconButton icon={RefreshCw} label="刷新状态" disabled={!!busy} onClick={refresh} />
        </div>
      </div>
      <div className="content">
        {offline && <Alert tone="error">无法连接本地服务，当前内容可能已过期。正在尝试重新连接。</Alert>}
        {!dialogs.length && error && <div className="error-banner"><Alert tone="error">{error}</Alert>
          <IconButton icon={X} label="关闭提示" onClick={clearError} /></div>}
        <Recovery />
        <div className="page-body" inert={!!state.pending || !!busy}>
        {page === 'deploy' && <Deployment />}
        {page === 'servers' && <Servers />}
        {page === 'profiles' && <Profiles />}
        {page === 'providers' && <Providers />}
        {page === 'routes' && <Routes />}
        {page === 'gateway' && <Gateway />}
        {page === 'history' && <>
          <PageTitle title="部署历史" subtitle="查看远端写入记录，恢复每个 Agent 的上一次配置。" />
          <HistoryPanel full />
        </>}
        </div>
      </div>
    </main>
    {dialogs.map((spec, i) => <Modal key={i + spec.kind} spec={spec} />)}
    {message && !dialogs.length && <div className="toast" role="status"><CheckCircle2 />{message}</div>}
  </div>
}

export function App() {
  const [state, setState] = useState<State>()
  const [page, setPage] = useState<Page>('deploy')
  const [serverId, selectServer] = useState('')
  const [profileId, selectProfile] = useState('')
  const [busy, setBusy] = useState('')
  const [dialogs, setDialogs] = useState<DialogSpec[]>([])
  const [error, setError] = useState('')
  const [message, setMessage] = useState('')
  const [offline, setOffline] = useState(false)
  const sequence = useRef(0)
  const running = useRef(false)
  const reload = useCallback(async () => {
    const index = ++sequence.current
    try {
      const next = await request<State>('state')
      if (index !== sequence.current) return next
      setState(next)
      setOffline(false)
      if (!next.unlocked) {
        setDialogs([]); selectServer(''); selectProfile(''); setPage('deploy'); setMessage('')
        document.title = 'Relay · Agent 配置中心'
      }
      if (next.unlocked) {
        selectServer(id => next.servers.some(s => s.id === id) ? id : next.servers[0]?.id ?? '')
        selectProfile(id => next.profiles.some(p => p.id === id) ? id : next.profiles[0]?.id ?? '')
      }
      if (next.pending) setDialogs(current => current.filter(d => d.kind === 'discard' || d.kind === 'lock' ||
        (d.kind === 'server' && !!d.item && d.item.id === next.pending?.serverId)))
      return next
    } catch (reason) {
      if (sequence.current === index) setOffline(true)
      throw reason
    }
  }, [])
  useEffect(() => {
    const poll = () => { if (!running.current && !document.hidden) void reload().catch(() => {}) }
    void reload().catch(() => {})
    const timer = setInterval(poll, 5000)
    document.addEventListener('visibilitychange', poll)
    return () => { clearInterval(timer); document.removeEventListener('visibilitychange', poll) }
  }, [reload])
  useEffect(() => {
    if (!message) return
    const timer = setTimeout(() => setMessage(''), 3800)
    return () => clearTimeout(timer)
  }, [message])
  const run: Session['run'] = async (label, fn) => {
    if (running.current) return
    running.current = true
    ++sequence.current
    setBusy(label); setError(''); setMessage('')
    try { await fn() }
    catch (reason) {
      setError(reason instanceof ApiError ? reason.message : '无法完成操作，请刷新后重试。')
      await reload().catch(() => {})
    } finally { running.current = false; setBusy('') }
  }
  const refresh = () => void run('刷新中', async () => { await reload() })
  if (!state) return <main className="loading"><Brand />
    {offline ? <><p>无法连接本地 Relay 服务。</p><Button onClick={refresh}>重新连接</Button></> : <LoaderCircle className="spin" />}</main>
  if (!state.unlocked) return <Vault initialized={state.initialized} busy={busy}
    error={offline ? '本地服务暂时离线，请确认 Relay 正在运行。' : error}
    unlock={password => void run('解锁中', async () => {
      await request('unlock', {password})
      const next = await reload()
      if (!next.unlocked) setError('无法建立会话，请确认浏览器已允许本机 Cookie。')
    })} />

  const close = () => { setError(''); setDialogs(current => current.slice(0, -1)) }
  const session: Session = {
    state, busy, error, run, selectServer, selectProfile, close,
    selectedServer: state.servers.find(s => s.id === serverId),
    selectedProfile: state.profiles.find(p => p.id === profileId),
    navigate: p => { setError(''); setPage(p) },
    notice: setMessage,
    open: d => { setError(''); setDialogs(current => [...current, d]) },
    replace: d => {
      setError('')
      setDialogs(current => [...current.slice(0, -1), d])
      if (d.kind === 'token') void reload().catch(() => {})
    },
    mutate: (path, body, success, done) => {
      void run(progress[path] || (path.endsWith('/delete') ? '正在删除' : '正在保存'), async () => {
        const saved = await request<{id?: string}>(path, body)
        await reload()
        if (done) done(saved.id)
        else close()
        setMessage(success)
      })
    },
  }
  return <SessionContext.Provider value={session}>
    <Workspace page={page} offline={offline} dialogs={dialogs} refresh={refresh} message={message} clearError={() => setError('')} />
  </SessionContext.Provider>
}
