import { useEffect, useRef, useState } from 'react'
import {
  ArrowRight,
  ArrowRightLeft,
  Check,
  ChevronRight,
  FileDiff,
  History as Clock,
  Monitor,
  Pencil,
  Plus,
  RotateCcw,
  Server as ServerIcon,
  ShieldCheck,
  SquareTerminal,
  Trash2,
  Unplug,
  WifiOff,
} from 'lucide-react'
import {
  agentInfo,
  agents,
  formatTime,
  modes,
  profileTarget,
  request,
  workspaceLabel,
  historyActions,
  type History,
  type Preview,
  type Selection,
  type Server,
} from './api'
import { useSession } from './context'
import {
  AgentMark,
  Alert,
  Badge,
  Button,
  Dialog,
  Empty,
  FormButtons,
  IconButton,
  PageTitle,
  SearchField,
} from './ui'

export function checkEndpoint(server: Server) {
  const host = server.host.includes(':') ? '[' + server.host + ']' : server.host
  return server.username + '@' + host + ':' + server.port
}

export function Connect() {
  const { state, open, connect } = useSession()
  const [query, setQuery] = useState('')
  const w = state.workspace
  const term = query.toLowerCase().trim()
  const showLocal = '本机'.includes(term)
  const matches = state.servers.filter((s) => (s.name + ' ' + checkEndpoint(s)).toLowerCase().includes(term))
  return (
    <Dialog picker title="连接服务器" subtitle="连接后，Agent 页将显示这台服务器的当前配置。">
      <SearchField label="搜索主机、用户名或地址" value={query} onChange={setQuery} />
      <div className="picker">
        {showLocal && (
          <button type="button" className="pick-row" disabled={w.local} onClick={() => connect()}>
            <Monitor />
            <span>
              本机<small>{w.local ? w.endpoint : '断开管理连接，继续保留已启用的网关隧道'}</small>
            </span>
            {w.local ? <Check /> : <Unplug />}
          </button>
        )}
        <h3>SSH 主机</h3>
        {matches.map((s) => (
          <div className="connection-row" key={s.id}>
            <button
              className="pick-row"
              type="button"
              onClick={() => connect(s.id)}
              disabled={w.id === s.id && w.online}
            >
              {w.id === s.id && !w.online ? <WifiOff /> : <ServerIcon />}
              <span>
                {s.name}
                <small>{checkEndpoint(s)}</small>
              </span>
              {w.id === s.id ? (
                w.online ? (
                  <Badge tone="good">当前连接</Badge>
                ) : (
                  <Badge tone="amber">重新连接</Badge>
                )
              ) : (
                <ChevronRight />
              )}
            </button>
            <IconButton
              label={'编辑 ' + s.name}
              icon={Pencil}
              onClick={() => open({ kind: 'server', item: s, select: w.id === s.id })}
            />
            <IconButton
              label={'删除 ' + s.name}
              icon={Trash2}
              className="remove"
              disabled={w.id === s.id}
              onClick={() => open({ kind: 'delete', collection: 'servers', id: s.id, name: s.name })}
            />
          </div>
        ))}
        {!matches.length && (
          <small className="picker-hint">{query ? '没有匹配的主机。' : '还没有保存 SSH 主机。'}</small>
        )}
        <div className="picker-tools">
          <button type="button" onClick={() => open({ kind: 'server', select: true })}>
            <Plus />
            添加 SSH 服务器
          </button>
        </div>
      </div>
    </Dialog>
  )
}

export function Switcher() {
  const { state, open, review } = useSession()
  const [query, setQuery] = useState('')
  const [focus, move] = useState(0)
  const list = useRef<HTMLDivElement>(null)
  const items = [
    ...agents.map((agent) => ({
      name: agentInfo[agent].name,
      subtitle: '选择配置或模型',
      agent,
      run: () => open({ kind: 'pick', agent }),
    })),
    ...state.presets.map((p) => ({
      name: p.name,
      subtitle: '切换方案',
      agent: undefined,
      run: () => review({ presetId: p.id }, true),
    })),
    ...state.profiles.map((p) => ({
      name: p.name,
      subtitle: agentInfo[p.agent].name + ' · ' + profileTarget(p, state),
      agent: p.agent,
      run: () => review({ profileId: p.id }),
    })),
  ].filter((i) => (i.name + ' ' + i.subtitle).toLowerCase().includes(query.trim().toLowerCase()))
  useEffect(() => {
    const input = list.current?.querySelector('input')
    input?.focus()
  }, [])
  const active = Math.min(focus, Math.max(items.length - 1, 0))
  useEffect(() => {
    const row = list.current?.querySelector('[data-selected=true]')
    if (!row) return
    row.scrollIntoView?.({ block: 'nearest' })
    // The search box stays pinned while the results scroll upward.
    const search = list.current?.querySelector('.search')
    const pane = list.current?.closest('.modal-body')
    if (search && pane) {
      const covered = search.getBoundingClientRect().bottom - row.getBoundingClientRect().top
      if (covered > 0) pane.scrollTop -= covered
    }
  }, [active, query])
  return (
    <Dialog title="快速切换" subtitle={workspaceLabel(state)} onSubmit={() => items[active]?.run()}>
      <div
        className="picker switcher"
        ref={list}
        onKeyDown={(e) => {
          if (e.nativeEvent.isComposing || !items.length) return
          if (e.key === 'Enter') {
            e.preventDefault()
            if (!e.repeat) items[active].run()
          }
          if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
            e.preventDefault()
            const next = (active + (e.key === 'ArrowDown' ? 1 : -1) + items.length) % items.length
            move(next)
            // Keep typing in the search field, but move real button focus after
            // Tab so keyboard activation and the highlighted result always agree.
            if (e.target instanceof HTMLButtonElement) {
              list.current
                ?.querySelectorAll<HTMLButtonElement>('[data-selected]')
                [next]?.focus({ preventScroll: true })
            }
          }
        }}
      >
        <SearchField
          value={query}
          label="搜索 Agent、模型、方案或配置"
          onChange={(q) => {
            setQuery(q)
            move(0)
          }}
        />
        {items.map((item, i) => (
          <button
            type="button"
            key={item.name + i}
            data-selected={i === active}
            className="pick-row"
            onClick={item.run}
            onFocus={() => move(i)}
          >
            {item.agent ? <AgentMark agent={item.agent} /> : <ArrowRightLeft />}
            <span>
              {item.name}
              <small>{item.subtitle}</small>
            </span>
            <ChevronRight />
          </button>
        ))}
        {!items.length && <p className="empty-row">没有匹配的配置</p>}
      </div>
    </Dialog>
  )
}

export function PreviewDialog({
  preview,
  targetId,
  selection,
}: {
  preview: Preview
  targetId: string
  selection: Selection
}) {
  const { state, run, reload, reset, notice, busy } = useSession()
  const [p, setPreview] = useState(preview)
  const [consumed, setConsumed] = useState(false)
  const [selected, indexFile] = useState(0)
  const file = p.files[selected]
  const restore = 'restoreAgent' in selection ? agentInfo[selection.restoreAgent].name : ''
  const live = state.workspace.id === targetId && state.workspace.online
  const apply = () =>
    run(consumed ? '正在核对文件' : restore ? '正在恢复' : '正在切换', async () => {
      if (!live) return
      if (consumed) {
        const fresh = await request<Preview>('preview', { serverId: targetId, ...selection })
        setPreview(fresh)
        indexFile(0)
        setConsumed(false)
        return
      }
      // The backend invalidates this ID before checking for external changes.
      setConsumed(true)
      await request('switch', { previewId: p.previewId })
      const done = restore
        ? restore + ' 已退出接管，已恢复原配置。'
        : '已切换到「' + p.name + '」。新开 Agent 会话即可使用。'
      await reload(done)
      reset()
      notice(done)
    })
  return (
    <Dialog
      title={restore ? '退出 ' + restore + ' 接管' : '切换到「' + p.name + '」'}
      wide
      subtitle={workspaceLabel(state)}
      onSubmit={apply}
      actions={
        <FormButtons
          label={
            consumed
              ? '重新预览'
              : restore
                ? '确认恢复'
                : '确认切换' + (p.choices.length > 1 ? ' ' + p.choices.length + ' 个 Agent' : '')
          }
          disabled={!live}
          icon={restore ? RotateCcw : ArrowRight}
        />
      }
    >
      {!live && <Alert tone="error">目标已改变或断开，请关闭窗口并重新选择。</Alert>}
      {live && consumed && !busy && (
        <Alert tone="warning">这份预览已失效，请重新预览最新文件后再确认。</Alert>
      )}
      <div className="summary-lines">
        {p.choices.map((c) => (
          <div className="summary-line" key={c.agent}>
            <AgentMark agent={c.agent} />
            <strong>{agentInfo[c.agent].name}</strong>
            <ChevronRight />
            <span>{restore ? '恢复原配置' : c.name}</span>
            {!restore && <Badge>{modes[c.mode]}</Badge>}
          </div>
        ))}
      </div>
      {restore && (
        <p>
          将退出「{p.name}」，还原这 {p.restoreCount} 次切换前的文件。已保存的配置仍在配置库中。此操作会结束该
          Agent 当前的撤销链。
        </p>
      )}
      {p.created && (
        <small>确认后将保存为可复用配置{p.createdRoute ? '，并创建一个单模型路由组' : ''}。</small>
      )}
      {p.warnings.length > 0 && (
        <Alert tone="warning">
          {p.warnings.map((w) => (
            <div key={w}>{w}</div>
          ))}
        </Alert>
      )}
      <div>
        <div className="preview-tabs">
          {p.files.map((f, i) => (
            <button type="button" key={f.path} onClick={() => indexFile(i)} aria-pressed={selected === i}>
              <FileDiff />
              ~/{f.path}
              {!f.changed ? ' · 相同' : ''}
            </button>
          ))}
        </div>
        {file && (
          <div className="diff">
            <div>
              <h3>当前</h3>
              <pre>{file.before ?? '尚未创建'}</pre>
            </div>
            <div>
              <h3>{restore ? '恢复后' : '切换后'}</h3>
              <pre>{file.after ?? '删除文件'}</pre>
            </div>
          </div>
        )}
      </div>
      <small className="inline">
        <ShieldCheck />
        {restore
          ? '恢复前会再次核对文件。再次接管时需重新选择配置。'
          : '预览已隐藏密钥。应用前会核对原文件并自动加密备份。'}
      </small>
    </Dialog>
  )
}

export function HistoryPanel() {
  const { state, open } = useSession()
  const [query, setQuery] = useState('')
  const rows = state.history.filter(
    (h) =>
      h.serverId === state.workspace.id &&
      (h.profileName + ' ' + agentInfo[h.agent].name).toLowerCase().includes(query.trim().toLowerCase()),
  )
  return (
    <>
      <PageTitle title="切换记录" subtitle={'当前工作区 · ' + workspaceLabel(state)}>
        {!!state.historyCount && <Button onClick={() => open({ kind: 'trim' })}>清理备份</Button>}
        <SearchField value={query} label="搜索 Agent 或配置" onChange={setQuery} />
      </PageTitle>
      <section className="panel">
        {!rows.length ? (
          <Empty
            title={query ? '没有匹配的记录' : '还没有切换记录'}
            icon={Clock}
            description="在当前工作区切换后，这里会列出切换时间、受影响的文件和撤销入口。"
          />
        ) : (
          rows.map((h) => (
            <div key={h.id} className="resource spread">
              <div className="row-title">
                <AgentMark agent={h.agent} />
                <div>
                  <h3>
                    {agentInfo[h.agent].name} <span className="muted">{historyActions[h.action]}</span>{' '}
                    {h.action === 'restore' ? '从「' + h.profileName + '」退出' : h.profileName}
                  </h3>
                  <small>{h.paths.map((p) => '~/' + p).join(' · ')}</small>
                </div>
              </div>
              <div className="actions">
                <small>{formatTime(h.time)}</small>
                {h.canRollback && (
                  <Button
                    icon={RotateCcw}
                    disabled={!state.workspace.online}
                    onClick={() => open({ kind: 'rollback', item: h })}
                  >
                    撤销
                  </Button>
                )}
              </div>
            </div>
          ))
        )}
      </section>
    </>
  )
}

export function TrimHistory() {
  const { state, run, reload, reset, notice } = useSession()
  const [keep, setKeep] = useState(10)
  const [confirmed, setConfirmed] = useState(false)
  const trim = () =>
    run('正在清理', async () => {
      if (!confirmed) return
      const result = await request<{ removed: number }>('history/trim', {
        serverId: state.workspace.id,
        keep,
      })
      const done = result.removed ? '已移除 ' + result.removed + ' 条旧记录' : '没有可以移除的旧记录。'
      await reload(done)
      reset()
      notice(done)
    })
  return (
    <Dialog
      title="清理切换备份"
      subtitle={workspaceLabel(state)}
      onSubmit={trim}
      actions={<FormButtons label="清理旧记录" disabled={!confirmed} danger />}
    >
      <p>
        当前工作区有 {state.historyCount} 条记录。整个保险库占用{' '}
        {((state.vaultBytes || 0) / 1048576).toFixed(2)} MiB，最多 256 MiB。
      </p>
      <label className="field">
        <span>每个 Agent 保留的最近可撤销次数</span>
        <select
          value={keep}
          onChange={(e) => {
            setKeep(Number(e.target.value))
            setConfirmed(false)
          }}
        >
          {[1, 5, 10, 25].map((n) => (
            <option key={n} value={n}>
              {n} 次
            </option>
          ))}
        </select>
      </label>
      <Alert tone="warning">
        将删除当前工作区更早的备份、已撤销的记录及撤销日志。删掉首次备份后，无法通过接管开关恢复最初的文件。现有文件与其他工作区不受影响。
      </Alert>
      <label className="check">
        <input type="checkbox" checked={confirmed} onChange={(e) => setConfirmed(e.target.checked)} />
        我了解被清理的记录无法恢复
      </label>
    </Dialog>
  )
}

export function Rollback({ item }: { item: History }) {
  const { state, mutate } = useSession()
  const batch = item.batchId
    ? state.history.filter(
        (h) => h.batchId === item.batchId && h.serverId === item.serverId && h.action === 'deploy',
      )
    : []
  const [all, setAll] = useState(false)
  const rows = all ? batch : [item]
  const available =
    state.workspace.online &&
    item.serverId === state.workspace.id &&
    rows.every((row) => state.history.some((h) => h.id === row.id && h.canRollback))
  return (
    <Dialog
      title="撤销切换"
      subtitle={workspaceLabel(state)}
      actions={<FormButtons label="确认撤销" disabled={!available} danger />}
      onSubmit={() => {
        if (available) mutate('rollback', { id: item.id, all }, '已恢复先前的配置。请重新打开 Agent 会话。')
      }}
    >
      {!available && <Alert tone="error">切换记录已变化或目标不在线，请重新确认工作区。</Alert>}
      {batch.length > 1 && batch.every((h) => h.canRollback) && (
        <label className="check">
          <input type="checkbox" checked={all} onChange={(e) => setAll(e.target.checked)} />
          撤销本次方案中全部 {batch.length} 个 Agent 的改动
        </label>
      )}
      {rows.map((h) => (
        <div key={h.id}>
          <strong>
            {agentInfo[h.agent].name} · {h.profileName}
          </strong>
          {h.paths.map((path) => (
            <small key={path}>~/{path}</small>
          ))}
        </div>
      ))}
      <Alert tone="warning">将恢复切换前的内容，删除本次新建的文件。如果文件被另外修改过，撤销会停止。</Alert>
    </Dialog>
  )
}

export function Recovery() {
  const {
    state: { pending, servers, workspace: w },
    mutate,
    open,
    busy,
    connect,
  } = useSession()
  if (!pending) return null
  const server = servers.find((item) => item.id === pending.serverId)
  const ready = pending.serverId === w.id && w.online
  return (
    <Alert tone="warning">
      <strong>
        上次切换中断 · {server?.name || pending.serverName} / {pending.profileName}
      </strong>
      {server && <code>{checkEndpoint(server)}</code>}
      <p>其他操作已暂停。Relay 会先核对文件，再恢复备份。检测到其他改动时不会覆盖。</p>
      <small>{pending.paths.join(' · ')}</small>
      <div className="actions">
        {ready ? (
          <Button disabled={!!busy} onClick={() => mutate('recover', {}, '已恢复切换前的配置')}>
            检查并恢复
          </Button>
        ) : server ? (
          <Button disabled={!!busy} icon={SquareTerminal} onClick={() => connect(server.id)}>
            连接目标
          </Button>
        ) : (
          <span>请返回原计算机和用户目录恢复。</span>
        )}
        {server && (
          <Button disabled={!!busy} onClick={() => open({ kind: 'server', item: server })}>
            更新 SSH 凭据
          </Button>
        )}
        <Button disabled={!!busy} variant="ghost" onClick={() => open({ kind: 'discard' })}>
          放弃备份
        </Button>
      </div>
    </Alert>
  )
}
