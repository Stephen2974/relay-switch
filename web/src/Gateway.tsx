import { useState } from 'react'
import { Activity, Cable, KeyRound, Plus, Radio, Trash2 } from 'lucide-react'
import { formatTime, request } from './api'
import { useSession } from './context'
import { Alert, Badge, Button, CopyButton, Dialog, Field, FormButtons, IconButton, PageTitle } from './ui'
import { TunnelStatus, TunnelToggle } from './Library'

export function KeyDialog() {
  const { state, run, replace, open } = useSession()
  const [label, setLabel] = useState('')
  const [routeId, setRouteId] = useState('')
  return (
    <Dialog
      title="创建网关密钥"
      subtitle="供其他本机应用调用。Agent 切换到网关时会获得单独的密钥。"
      onSubmit={() =>
        run('创建密钥中', async () => {
          if (!routeId) return
          const data = await request<{ token: string }>('keys/create', { label: label.trim(), routeId })
          replace({ kind: 'token', label, token: data.token })
        })
      }
      actions={<FormButtons label="创建密钥" disabled={!routeId} />}
    >
      <Field label="密钥名称">
        <input
          value={label}
          required
          maxLength={80}
          placeholder="例如，本机编辑器"
          onChange={(e) => setLabel(e.target.value)}
        />
      </Field>
      <Field label="路由权限">
        <select value={routeId} required onChange={(e) => setRouteId(e.target.value)}>
          <option value="">请选择路由组</option>
          {state.routes.map((r) => (
            <option value={r.id} key={r.id}>
              {r.name}
            </option>
          ))}
          <option value="*">全部路由组</option>
        </select>
      </Field>
      {routeId === '*' && (
        <Alert tone="warning">持有此密钥的应用可以用模型别名访问所有当前和未来的路由组。</Alert>
      )}
      {!state.routes.length && (
        <Button icon={Plus} onClick={() => open({ kind: 'route' })}>
          创建路由组
        </Button>
      )}
    </Dialog>
  )
}

export function TokenDialog({ label, token }: { label: string; token: string }) {
  const { close } = useSession()
  return (
    <Dialog
      title="保存网关密钥"
      subtitle={label}
      actions={
        <Button variant="primary" onClick={close}>
          我已保存
        </Button>
      }
    >
      <Alert tone="warning">密钥仅显示这一次。请复制并保存在安全的位置。</Alert>
      <div className="code-line token">
        <code>{token}</code>
        <CopyButton label="复制网关密钥" value={token} />
      </div>
    </Dialog>
  )
}

export function Gateway() {
  const { state, open } = useSession()
  const { stats } = state
  const endpoint = 'http://127.0.0.1:' + state.gatewayPort
  const metrics = [
    ['网关请求', stats.requests],
    ['进行中', stats.active],
    ['失败', stats.failures],
    ['输入 Token', stats.inputTokens],
    ['输出 Token', stats.outputTokens],
  ] as const
  return (
    <>
      <PageTitle title="本地网关" subtitle="查看当前会话的请求情况，管理访问密钥与 SSH 隧道。">
        <Button variant="primary" icon={Plus} onClick={() => open({ kind: 'key' })}>
          创建网关密钥
        </Button>
      </PageTitle>
      <section className="panel gateway">
        <div className="panel-head">
          <h2>
            <Radio />
            本机地址
          </h2>
          <div className="code-line">
            <code>{endpoint}</code>
            <CopyButton value={endpoint} />
          </div>
        </div>
        <div className="metrics">
          {metrics.map(([name, value]) => (
            <div key={name}>
              <span>{name}</span>
              <strong>{value.toLocaleString('zh-CN')}</strong>
            </div>
          ))}
        </div>
        <details className="gateway-help">
          <summary>如何接入本机应用</summary>
          <p>创建路由组和网关密钥。在应用中填入对应的基础地址、网关密钥和路由组的模型别名。</p>
          {['OpenAI 兼容', 'Anthropic / Gemini'].map((label, index) => {
            const url = index ? endpoint : endpoint + '/v1'
            return (
              <div className="spread" key={label}>
                <span>{label}</span>
                <div className="code-line">
                  <code>{url}</code>
                  <CopyButton label={'复制 ' + label + ' 地址'} value={url} />
                </div>
              </div>
            )
          })}
        </details>
      </section>
      <section className="panel">
        <div className="panel-head">
          <h2>
            <Activity />
            上游请求
          </h2>
          <small>仅记录请求元数据</small>
        </div>
        {!stats.events.length ? (
          <p className="empty-row">尚无网关请求</p>
        ) : (
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th>时间</th>
                  <th>路由组</th>
                  <th>供应商 / 模型</th>
                  <th>状态</th>
                  <th>耗时</th>
                </tr>
              </thead>
              <tbody>
                {stats.events.map((e, index) => (
                  <tr key={index}>
                    <td className="time">{formatTime(e.time)}</td>
                    <td>{e.route}</td>
                    <td>
                      {e.provider}
                      <small>{e.model}</small>
                    </td>
                    <td>
                      <Badge tone={e.status >= 200 && e.status < 400 ? 'good' : 'red'}>
                        {e.status || '失败'}
                      </Badge>
                    </td>
                    <td className="time">{e.latencyMs} ms</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
      <section className="panel">
        <div className="panel-head">
          <h2>
            <KeyRound />
            网关密钥<Badge>{state.keys.length}</Badge>
          </h2>
        </div>
        {state.keys.length ? (
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th>名称</th>
                  <th>路由权限</th>
                  <th>创建时间</th>
                  <th>操作</th>
                </tr>
              </thead>
              <tbody>
                {state.keys.map((k) => (
                  <tr key={k.id}>
                    <td>{k.label}</td>
                    <td>
                      {k.routeId === '*' ? '全部路由组' : state.routes.find((r) => r.id === k.routeId)?.name}
                    </td>
                    <td className="time">{formatTime(k.created)}</td>
                    <td>
                      <IconButton
                        label={'撤销 ' + k.label}
                        className="remove"
                        icon={Trash2}
                        onClick={() => open({ kind: 'delete', name: k.label, collection: 'keys', id: k.id })}
                      />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <p className="empty-row">还没有单独创建的本机应用密钥</p>
        )}
      </section>
      <section className="panel">
        <div className="panel-head">
          <h2>
            <Cable />
            SSH 反向隧道
          </h2>
        </div>
        {state.servers.length ? (
          <div className="table-wrap">
            <table>
              <thead>
                <tr>
                  <th>服务器</th>
                  <th>远端地址</th>
                  <th>状态</th>
                  <th>操作</th>
                </tr>
              </thead>
              <tbody>
                {state.servers.map((s) => (
                  <tr key={s.id}>
                    <td>{s.name}</td>
                    <td>
                      <code>127.0.0.1:{s.tunnelPort}</code>
                    </td>
                    <td>
                      <TunnelStatus server={s} />
                    </td>
                    <td>
                      <TunnelToggle server={s} />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <p className="empty-row">远端 Agent 使用网关时会自动建立隧道</p>
        )}
      </section>
    </>
  )
}
