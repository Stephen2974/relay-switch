import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import {
  CheckCircle2,
  ChevronDown,
  Command,
  LoaderCircle,
  LockKeyhole,
  Minus,
  Monitor,
  Radio,
  RefreshCw,
  Settings2,
  ShieldCheck,
  Square,
  SquareTerminal,
  X,
} from 'lucide-react'
import { ApiError, request, type Preview, type Selection, type State } from './api'
import { SessionContext, useSession, type DialogSpec, type Page, type Session } from './context'
import { AgentHome, Capture, Picker, PresetEditor } from './Agents'
import { Gateway, KeyDialog, TokenDialog } from './Gateway'
import { Profiles, Providers, Routes } from './Library'
import { ProfileEditor } from './ProfileEditor'
import { ProviderEditor, RouteEditor } from './RoutingEditors'
import { ServerEditor } from './ServerEditor'
import { Connect, HistoryPanel, PreviewDialog, Recovery, Rollback, Switcher, TrimHistory } from './Workspace'
import { Settings, Unlock, fastSwitch, toTray } from './Vault'
import { native } from './native'
import { Alert, Brand, Button, Dialog, FormButtons, IconButton, ReadProgress } from './ui'

const tabs: [Page, string][] = [
  ['agents', 'Agent'],
  ['profiles', '配置库'],
  ['providers', '供应商'],
  ['routes', '路由'],
  ['gateway', '网关'],
  ['history', '记录'],
]

function Modal({ spec }: { spec: DialogSpec }) {
  const { state, mutate } = useSession()
  // React may remove the dialog before the webview restores focus. Only
  // intervene if no other control has taken focus after the stack changes.
  useLayoutEffect(() => {
    const trigger = document.activeElement
    return () =>
      queueMicrotask(() => {
        if (
          trigger instanceof HTMLElement &&
          trigger.isConnected &&
          document.activeElement === document.body
        ) {
          trigger.focus({ preventScroll: true })
        }
      })
  }, [])
  switch (spec.kind) {
    case 'unlock':
      return <Unlock then={spec.then} />
    case 'settings':
      return <Settings />
    case 'switcher':
      return <Switcher />
    case 'pick':
      return <Picker {...spec} />
    case 'capture':
      return <Capture {...spec} />
    case 'preset':
      return <PresetEditor {...spec} />
    case 'connect':
      return <Connect />
    case 'server':
      return <ServerEditor {...spec} />
    case 'profile':
      return <ProfileEditor {...spec} />
    case 'provider':
      return <ProviderEditor {...spec} />
    case 'route':
      return <RouteEditor {...spec} />
    case 'preview':
      return <PreviewDialog {...spec} />
    case 'rollback':
      return <Rollback item={spec.item} />
    case 'trim':
      return <TrimHistory />
    case 'key':
      return <KeyDialog />
    case 'token':
      return <TokenDialog {...spec} />
    case 'delete': {
      const revoke = spec.collection === 'keys'
      return (
        <Dialog
          title={revoke ? '撤销网关密钥' : '删除记录'}
          actions={<FormButtons label={revoke ? '确认撤销' : '确认删除'} danger />}
          onSubmit={() =>
            mutate(spec.collection + '/delete', { id: spec.id }, revoke ? '网关密钥已撤销' : '已删除')
          }
        >
          <p>
            确定{revoke ? '撤销' : '删除'}「{spec.name}」吗？此操作无法撤销。
          </p>
          {spec.collection === 'servers' && (
            <Alert tone="warning">
              本机上的这台主机备份和切换记录也会被删除，关联密钥将撤销，隧道会关闭。远端文件会保留。
            </Alert>
          )}
          {revoke && <Alert tone="warning">使用此密钥的应用将无法再发起请求。</Alert>}
        </Dialog>
      )
    }
    case 'stopTunnel':
      return (
        <Dialog
          title="关闭反向隧道"
          actions={<FormButtons label="关闭隧道" danger />}
          onSubmit={() => mutate('servers/tunnel', { id: spec.item.id, enabled: false }, '隧道已关闭')}
        >
          <p>关闭后，{spec.item.name} 上使用这条隧道的 Agent 会失去网关连接。</p>
        </Dialog>
      )
    case 'discard':
      return (
        <Dialog
          title="放弃中断备份"
          actions={<FormButtons label="确认放弃" danger />}
          onSubmit={() => mutate('recover', { discard: true }, '已放弃中断备份')}
        >
          <Alert tone="warning">本次恢复记录会被删除，已经写入的文件会保留。请先确认已手动处理。</Alert>
        </Dialog>
      )
    case 'lock':
      return (
        <Dialog
          title="锁定保险库"
          actions={<FormButtons label="锁定" icon={LockKeyhole} />}
          onSubmit={() => mutate('lock', {}, '')}
        >
          <p>锁定会结束管理连接、停止网关转发并关闭隧道。直连配置不受影响。</p>
          {state.remembered && <small>本机自动解锁也将取消。</small>}
        </Dialog>
      )
    case 'quit':
      return (
        <Dialog
          title="退出 Relay Switch"
          actions={<FormButtons label="退出应用" />}
          onSubmit={() => void native.quit()}
        >
          <p>退出会关闭 SSH 隧道并停止本机网关。使用网关的 Agent 会暂停访问模型。</p>
        </Dialog>
      )
  }
}

function WindowActions({ platform }: { platform?: string }) {
  if (platform !== 'windows') return null
  return (
    <div className="window-buttons">
      <button aria-label="最小化" onClick={() => void native.minimize()}>
        <Minus />
      </button>
      <button aria-label="最大化或还原" onClick={() => void native.maximize()}>
        <Square />
      </button>
      <button className="quit" aria-label="关闭窗口" onClick={() => void native.close()}>
        <X />
      </button>
    </div>
  )
}

function Shell({
  page,
  dialogs,
  networkError,
  success,
  dismiss,
}: {
  page: Page
  dialogs: DialogSpec[]
  networkError: boolean
  success: string
  dismiss: () => void
}) {
  const { state, busy, open, navigate, refresh, error, run, reload, notice } = useSession()
  const { workspace: w } = state
  const locked = state.initialized && !state.unlocked
  const pane = useRef<HTMLElement>(null)
  useEffect(() => {
    if (pane.current) pane.current.scrollTop = 0
  }, [page, w.id])
  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.isComposing || !(e.ctrlKey || e.metaKey) || e.altKey) return
      const k = e.code === 'Comma' ? ',' : e.key.toLowerCase()
      if (!['l', 'k', 'p', 'r', ',', '1', '2', '3', '4', '5', '6'].includes(k)) return
      e.preventDefault()
      if (locked || busy || dialogs.length || state.pending) return
      if (k === 'l' && state.unlocked) open({ kind: 'lock' })
      if (k === 'k' && w.online) open({ kind: 'switcher' })
      if (k === 'p' && e.shiftKey) open({ kind: 'connect' })
      if (k === 'r') refresh()
      if (k === ',') open({ kind: 'settings' })
      if (Number(k)) navigate(tabs[Number(k) - 1][0])
    }
    document.addEventListener('keydown', key)
    return () => document.removeEventListener('keydown', key)
  }, [busy, dialogs, open, locked, navigate, refresh, state, w.online])
  return (
    <div className={'shell ' + state.platform}>
      <header className="title-bar">
        <Brand />
        {!locked && (
          <>
            <nav aria-label="主导航" inert={!!busy || !!state.pending}>
              {tabs.map(([id, label], i) => (
                <button
                  key={id}
                  title={label + ' · ' + (state.platform === 'darwin' ? '⌘' : 'Ctrl') + ' ' + (i + 1)}
                  aria-current={page === id ? 'page' : undefined}
                  onClick={() => navigate(id)}
                >
                  {label}
                </button>
              ))}
            </nav>
            <div className="toolbar">
              <IconButton
                label="快速切换"
                icon={Command}
                disabled={!!busy || !!state.pending || !w.online}
                onClick={() => open({ kind: 'switcher' })}
              />
              <IconButton label="刷新当前配置" icon={RefreshCw} disabled={!!busy} onClick={refresh} />
              <IconButton
                label="设置"
                icon={Settings2}
                disabled={!!busy || !!state.pending}
                onClick={() => open({ kind: 'settings' })}
              />
            </div>
          </>
        )}
        <WindowActions platform={state.platform} />
      </header>
      {locked ? (
        <Unlock locked />
      ) : (
        <>
          <main className="scroll-pane" ref={pane}>
            <div className="content">
              {networkError && <Alert tone="error">桌面服务暂时未响应，正在尝试重新连接。</Alert>}
              {!state.gatewayOnline && (
                <Alert tone="warning">
                  网关端口 {state.gatewayPort} 不可用。直连和文件切换仍可使用。
                  <Button
                    variant="text"
                    onClick={() =>
                      run('正在重试', async () => {
                        const ok = await native.retryGateway()
                        const result = ok ? '本地网关已启动' : '端口仍不可用，请关闭其他网关或更换端口。'
                        await reload(result)
                        notice(result)
                      })
                    }
                  >
                    重试
                  </Button>
                </Alert>
              )}
              {!dialogs.length && error && (
                <div className="error-banner">
                  <Alert tone="error">{error}</Alert>
                  <IconButton label="关闭提示" icon={X} onClick={dismiss} />
                </div>
              )}
              <Recovery />
              {(state.vaultBytes || 0) > 192 * 1024 * 1024 && !state.pending && (
                <Alert tone="warning">保险库已使用超过 75% 容量。可在「记录」中清理不再需要的备份。</Alert>
              )}
              <div className="page-body" inert={!!state.pending || !!busy}>
                {page === 'agents' && <AgentHome />}
                {page === 'profiles' && <Profiles />}
                {page === 'providers' && <Providers />}
                {page === 'routes' && <Routes />}
                {page === 'gateway' && <Gateway />}
                {page === 'history' && <HistoryPanel />}
              </div>
            </div>
          </main>
          <footer className="status-bar" inert={!!busy || !!state.pending}>
            <button
              className={'target-status ' + (w.local ? 'local' : w.online ? 'remote' : 'offline')}
              title={w.endpoint}
              onClick={() => open({ kind: 'connect' })}
            >
              {w.local ? <Monitor /> : <SquareTerminal />}
              <strong>{w.local ? '本机' : (w.online ? 'SSH · ' : '离线 · ') + w.name}</strong>
              <ChevronDown />
            </button>
            <button onClick={() => navigate('gateway')}>
              <Radio />
              <i className={'dot ' + (state.gatewayOnline && state.unlocked ? 'green' : '')} />
              网关 {state.gatewayOnline ? state.gatewayPort : '离线'}
            </button>
            {!!state.servers.filter((s) => s.tunnel === 'online').length && (
              <button onClick={() => navigate('gateway')}>
                {state.servers.filter((s) => s.tunnel === 'online').length} 条隧道
              </button>
            )}
            <span className="right" />
            {busy && (
              <span className="inline" role="status">
                <LoaderCircle className="spin" />
                {busy}
              </span>
            )}
            <button onClick={() => open({ kind: 'switcher' })} disabled={!w.online}>
              快速切换 <kbd>{state.platform === 'darwin' ? '⌘' : 'Ctrl'} K</kbd>
            </button>
            <button onClick={() => open({ kind: state.unlocked ? 'lock' : 'unlock' })}>
              {state.unlocked ? <ShieldCheck /> : <LockKeyhole />}
              {state.unlocked ? '锁定保险库' : '设置保险库'}
            </button>
          </footer>
        </>
      )}
      {dialogs.length === 0 && <ReadProgress />}
      {dialogs.map((spec, i) => (
        <Modal key={i + spec.kind} spec={spec} />
      ))}
      {success && !dialogs.length && !locked && (
        <div role="status" className="toast">
          <CheckCircle2 />
          {success}
        </div>
      )}
    </div>
  )
}

type Followup = { profileId: string; targetId: string } | { serverId: string }
class RefreshPending extends Error {}
export function App() {
  const [state, setState] = useState<State>()
  const [page, setPage] = useState<Page>('agents')
  const [busy, setBusy] = useState('')
  const [dialogs, setDialogs] = useState<DialogSpec[]>([])
  const [error, setError] = useState('')
  const [success, notice] = useState('')
  const [offline, setOffline] = useState(false)
  const [completed, setCompleted] = useState('')
  const [queued, queue] = useState<Followup>()
  const sequence = useRef(0)
  const running = useRef(false)
  const started = useRef(false)
  const reset = useCallback(() => {
    setDialogs([])
    setError('')
  }, [])
  const reload = useCallback(async () => {
    const index = ++sequence.current
    try {
      const next = await request<State>('state')
      if (index !== sequence.current) return next
      setState(next)
      setOffline(false)
      setCompleted('')
      if (next.initialized && !next.unlocked) {
        setDialogs([])
        setPage('agents')
        notice('')
        queue(undefined)
      }
      if (next.pending)
        setDialogs((dialogs) =>
          dialogs.filter(
            (d) =>
              d.kind === 'discard' ||
              d.kind === 'lock' ||
              (d.kind === 'server' && d.item?.id === next.pending?.serverId),
          ),
        )
      return next
    } catch (reason) {
      if (index === sequence.current) setOffline(true)
      throw reason
    }
  }, [])
  // The write was acknowledged. Retry the status read once, never the write.
  // If the desktop stays unreachable, prevent further actions on stale data.
  const afterWrite = useCallback(
    async (message = '操作已完成') => {
      try {
        return await reload().catch(() => reload())
      } catch {
        setCompleted(message)
        throw new RefreshPending()
      }
    },
    [reload],
  )
  const run: Session['run'] = useCallback(
    async (label, fn) => {
      if (running.current) return
      running.current = true
      ++sequence.current
      setBusy(label)
      setError('')
      notice('')
      try {
        await fn()
      } catch (reason) {
        if (reason instanceof RefreshPending) {
          reset()
          queue(undefined)
          return
        }
        if (!(reason instanceof ApiError && reason.status === 499))
          setError(reason instanceof ApiError ? reason.message : '操作未完成，请刷新后重试。')
        await reload().catch(() => {})
      } finally {
        running.current = false
        setBusy('')
      }
    },
    [reload, reset],
  )
  useEffect(() => {
    void reload().catch(() => {})
    const poll = () => {
      if (!running.current && !document.hidden) void reload().catch(() => {})
    }
    const timer = setInterval(poll, 6000)
    document.addEventListener('visibilitychange', poll)
    return () => {
      clearInterval(timer)
      document.removeEventListener('visibilitychange', poll)
    }
  }, [reload])
  // A manual reconnect or a poll may be the first successful desktop reply.
  useEffect(() => {
    if (!state || busy || started.current) return
    started.current = true
    if (state.platform !== 'linux') void native.background(toTray()).catch(() => {})
    if (state.initialized || !state.workspace.local) return
    const current = sequence.current
    void request('inspect', { serverId: state.workspace.id })
      .then(() => {
        if (current === sequence.current && !running.current) void reload().catch(() => {})
      })
      .catch(() => {
        if (current === sequence.current) setError('未能读取本机配置，请点击「刷新当前配置」重试。')
      })
  }, [busy, reload, state])
  useEffect(() => {
    if (!success) return
    const timer = setTimeout(() => notice(''), 3600)
    return () => clearTimeout(timer)
  }, [success])
  const open = useCallback(
    (spec: DialogSpec) => {
      const needVault =
        !state?.unlocked &&
        !['unlock', 'settings', 'quit', 'switcher', 'pick', 'connect', 'preset'].includes(spec.kind)
      setError('')
      setDialogs((all) => [...all, needVault ? { kind: 'unlock', then: spec } : spec])
    },
    [state?.unlocked],
  )
  const refresh = useCallback(
    () =>
      void run('正在刷新', async () => {
        // During startup the connection screen already owns the retry error.
        if (!state || completed) {
          await reload().catch(() => {})
          return
        }
        if (state.workspace.online && (state.unlocked || !state.initialized)) {
          await request('inspect', { serverId: state.workspace.id })
        }
        await reload()
      }),
    [run, reload, state, completed],
  )
  useEffect(() => {
    const focus = () => {
      if (
        !state ||
        completed ||
        !state.unlocked ||
        !state.workspace.local ||
        dialogs.length ||
        running.current ||
        state.pending
      )
        return
      const ref = sequence.current
      void request('inspect', { serverId: state.workspace.id })
        .then(() => {
          if (!running.current && ref === sequence.current) void reload().catch(() => {})
        })
        .catch(() => {})
    }
    window.addEventListener('focus', focus)
    return () => window.removeEventListener('focus', focus)
  }, [state, completed, reload, dialogs])
  useEffect(
    () =>
      native.onCommand((command) => {
        if (command === 'locked' || command === 'lock-warning') {
          reset()
          void reload().catch(() => {})
          if (command === 'lock-warning') setError('自动解锁凭据未能移除。请解锁后在设置中重新关闭自动解锁。')
          return
        }
        if (
          !state ||
          completed ||
          (state.initialized && !state.unlocked) ||
          state.pending ||
          running.current ||
          dialogs.length
        )
          return
        if (command === 'switch' && state.workspace.online) open({ kind: 'switcher' })
        if (command === 'connect') open({ kind: 'connect' })
      }),
    [completed, dialogs, open, reload, reset, state],
  )
  const connect = useCallback(
    (id?: string) =>
      void run(id ? '正在连接 SSH' : '正在返回本机', async () => {
        await request(id ? 'workspaces/connect' : 'workspaces/local', id ? { serverId: id } : {})
        setPage('agents')
        const next = await afterWrite(id ? 'SSH 已连接' : '已返回本机')
        reset()
        notice(id ? '已连接 ' + next.workspace.name : '已返回本机')
      }),
    [afterWrite, reset, run],
  )
  const review = useCallback(
    (selection: Selection, force = false) =>
      void run('正在核对文件', async () => {
        if (!state?.workspace.online) {
          setError('目标已断开，请关闭窗口后重新连接。')
          return
        }
        const targetId = state.workspace.id
        const preview = await request<Preview>('preview', { serverId: targetId, ...selection })
        if (
          state.workspace.local &&
          preview.quickSafe &&
          fastSwitch() &&
          !force &&
          !('restoreAgent' in selection) &&
          !('presetId' in selection)
        ) {
          await request('switch', { previewId: preview.previewId })
          const done = '已切换到「' + preview.name + '」。请新开 Agent 会话。'
          await afterWrite(done)
          reset()
          notice(done)
        } else {
          open({ kind: 'preview', targetId, preview, selection })
        }
      }),
    [state, run, afterWrite, reset, open],
  )
  useEffect(() => {
    if (busy || !queued) return
    queue(undefined)
    if (!state?.unlocked || state.pending) return
    if ('serverId' in queued) connect(queued.serverId)
    // Saving a profile is local. Don't preview it if SSH dropped during the
    // save, or if a refresh now points to a different workspace.
    else if (state.workspace.online && state.workspace.id === queued.targetId)
      review({ profileId: queued.profileId }, true)
  }, [busy, queued, connect, review, state])
  // A newly issued token is visible exactly once. Keep it available for
  // copying before displaying the status retry screen.
  if (!state || (completed && !dialogs.some((d) => d.kind === 'token')))
    return (
      <div className="loading">
        <Brand />
        {completed ? (
          <>
            <p role="status">{completed}</p>
            <p>暂时无法读取最新状态。无需重复提交。</p>
            <Button loading={!!busy} onClick={refresh}>
              刷新状态
            </Button>
          </>
        ) : offline ? (
          <>
            <p>无法连接桌面服务。</p>
            <Button loading={!!busy} onClick={refresh}>
              重新连接
            </Button>
          </>
        ) : (
          <LoaderCircle className="spin" />
        )}
        <WindowActions
          platform={state?.platform ?? (navigator.userAgent.includes('Windows') ? 'windows' : undefined)}
        />
      </div>
    )
  const close = () => {
    setError('')
    setDialogs((all) => all.slice(0, -1))
  }
  const session: Session = {
    state,
    busy,
    error,
    open,
    close,
    reset,
    notice,
    reload: afterWrite,
    run,
    review,
    connect,
    refresh,
    selectedServer: state.servers.find((s) => s.id === state.workspace.id),
    selectServer: (serverId) => queue({ serverId }),
    selectProfile: (profileId) => queue({ profileId, targetId: state.workspace.id }),
    navigate: (next) => {
      setError('')
      setPage(next)
    },
    replace: (d) => {
      setError('')
      setDialogs((all) => [...all.slice(0, -1), d])
      if (d.kind === 'token') void afterWrite('网关密钥已创建').catch(() => {})
    },
    mutate: (path, body, success, done) => {
      void run(
        path.endsWith('/delete')
          ? '正在删除'
          : path === 'rollback'
            ? '正在撤销'
            : path === 'lock'
              ? '正在锁定'
              : '正在保存',
        async () => {
          const saved = await request<{ id?: string }>(path, body)
          await afterWrite(success || '保险库已锁定')
          if (done) done(saved.id)
          else if (['rollback', 'recover', 'lock', 'presets/delete'].includes(path)) reset()
          else close()
          notice(success)
        },
      )
    },
  }
  return (
    <SessionContext.Provider value={session}>
      <Shell
        page={page}
        dialogs={dialogs}
        networkError={offline}
        success={success}
        dismiss={() => setError('')}
      />
    </SessionContext.Provider>
  )
}
