import { useState } from 'react'
import { Check, Fingerprint, FolderOpen, ShieldCheck } from 'lucide-react'
import { native } from './native'
import { request, type Server } from './api'
import { useSession } from './context'
import { Alert, Button, CopyButton, Dialog, Field, FormButtons, SecretInput } from './ui'

export function ServerEditor({ item, select }: { item?: Server; select?: boolean }) {
  const { busy, state, mutate, close, selectServer, run } = useSession()
  const recovery = !!state.pending
  const [name, setName] = useState(item?.name ?? '')
  const [host, setHost] = useState(item?.host ?? '')
  const [port, setPort] = useState(String(item?.port ?? 22))
  const [username, setUsername] = useState(item?.username ?? '')
  const [auth, setAuth] = useState<Server['auth']>(item?.auth ?? 'agent')
  const [keyPath, setKeyPath] = useState(item?.keyPath ?? '')
  const [password, setPassword] = useState('')
  const [passphrase, setPassphrase] = useState('')
  const [tunnelPort, setTunnelPort] = useState(String(item?.tunnelPort ?? 17431))
  const [probe, setProbe] = useState({
    host: item?.host ?? '',
    port: item?.port ?? 22,
    fingerprint: item?.fingerprint ?? '',
  })
  const [verified, setVerified] = useState(!!item)
  const current = probe.host === host.trim() && probe.port === Number(port)
  const fingerprint = current ? probe.fingerprint : ''
  const changed =
    !!item && (host.trim() !== item.host || Number(port) !== item.port || item.fingerprint !== fingerprint)
  const usernameChanged = !!item && username.trim() !== item.username
  const needsPassword = !item?.hasPassword || changed || usernameChanged
  const validPort = Number.isInteger(Number(port)) && Number(port) > 0 && Number(port) <= 65535
  const readKey = () => {
    if (!host.trim() || !validPort) return
    setVerified(false)
    void run('读取指纹中', async () => {
      const data = await request<{ fingerprint: string }>('servers/probe', {
        host: host.trim(),
        port: Number(port),
      })
      setProbe({ host: host.trim(), port: Number(port), fingerprint: data.fingerprint })
    })
  }
  const save = () => {
    if (!verified || !fingerprint) return readKey()
    mutate(
      'servers/save',
      {
        id: item?.id,
        name: name.trim(),
        host: host.trim(),
        port: Number(port),
        username: username.trim(),
        auth,
        keyPath: auth === 'key' ? keyPath.trim() : '',
        password: auth === 'password' ? password : '',
        passphrase: auth === 'key' ? passphrase : '',
        fingerprint,
        tunnelPort: Number(tunnelPort),
      },
      item ? '已保存服务器' : '服务器已添加',
      (savedId) => {
        if (select && savedId) selectServer(savedId)
        close()
      },
    )
  }
  const updateHost = (value: string) => {
    setHost(value)
    setVerified(false)
    setPassword('')
    setPassphrase('')
  }
  return (
    <Dialog
      title={recovery ? '更新 SSH 凭据' : item ? '编辑服务器' : '添加服务器'}
      subtitle="使用 SSH 和 SFTP 连接远端用户的主目录。"
      onSubmit={save}
      actions={
        <FormButtons
          label={select ? '保存并连接' : item ? '保存更改' : '添加服务器'}
          disabled={!verified || !fingerprint}
        />
      }
    >
      <div className="grid-two">
        <Field label="服务器名称">
          <input
            readOnly={recovery}
            required
            value={name}
            placeholder="例如，开发机"
            onChange={(e) => setName(e.target.value)}
          />
        </Field>
        <Field label="SSH 用户名">
          <input
            readOnly={recovery}
            required
            value={username}
            placeholder="例如，ubuntu"
            autoCapitalize="none"
            onChange={(e) => {
              setUsername(e.target.value)
              setPassword('')
            }}
          />
        </Field>
      </div>
      <div className="grid-port">
        <Field label="主机地址">
          <input
            readOnly={recovery}
            required
            value={host}
            placeholder="域名或 IP 地址"
            spellCheck={false}
            onChange={(e) => updateHost(e.target.value)}
          />
        </Field>
        <Field label="SSH 端口">
          <input
            readOnly={recovery}
            type="number"
            min="1"
            max="65535"
            required
            value={port}
            onChange={(e) => {
              setPort(e.target.value)
              updateHost(host)
            }}
          />
        </Field>
      </div>
      <div className="fingerprint">
        <div className="spread">
          <strong>
            <Fingerprint />
            主机指纹
          </strong>
          <Button
            className="small"
            onClick={readKey}
            disabled={recovery || !host.trim() || !validPort}
            loading={busy === '读取指纹中'}
          >
            {fingerprint ? '重新读取' : '读取指纹'}
          </Button>
        </div>
        {fingerprint ? (
          <>
            <div className="code-line">
              <code>{fingerprint}</code>
              <CopyButton value={fingerprint} />
            </div>
            {changed && (
              <Alert tone="warning">
                服务器地址或指纹已更改。请通过独立渠道核对主机身份。已有切换记录的主机请另行添加。
              </Alert>
            )}
            <label className="check">
              <input
                type="checkbox"
                disabled={recovery}
                checked={verified}
                onChange={(e) => setVerified(e.target.checked)}
              />
              {item && !changed && verified ? (
                <>
                  <ShieldCheck />
                  已固定此主机指纹
                </>
              ) : (
                '已与服务器管理员或控制台核对，信任此指纹'
              )}
            </label>
          </>
        ) : (
          <small>保存前请先读取并核对指纹，此步骤不会发送 SSH 凭据。</small>
        )}
      </div>
      <Field label="身份验证方式">
        <select value={auth} onChange={(e) => setAuth(e.target.value as Server['auth'])}>
          <option value="agent">SSH Agent</option>
          <option value="key">本机私钥文件</option>
          <option value="password">密码</option>
        </select>
      </Field>
      {auth === 'agent' && <p className="hint">请先在本机 SSH Agent 中加载服务器接受的私钥。</p>}
      {auth === 'key' && (
        <>
          <div className="field">
            <span>私钥路径</span>
            <div className="actions">
              <input
                required
                aria-label="私钥路径"
                value={keyPath}
                placeholder="~/.ssh/id_ed25519"
                spellCheck={false}
                onChange={(e) => {
                  setKeyPath(e.target.value)
                  setPassphrase('')
                }}
              />
              <Button
                icon={FolderOpen}
                onClick={() =>
                  run('选择文件', async () => {
                    const path = await native.pickIdentity()
                    if (path) {
                      setKeyPath(path)
                      setPassphrase('')
                    }
                  })
                }
              >
                浏览
              </Button>
            </div>
          </div>
          <Field label="私钥口令（选填）">
            <SecretInput
              value={passphrase}
              placeholder={
                item?.hasPassphrase && !changed && !usernameChanged && keyPath.trim() === item.keyPath
                  ? '留空保留原口令'
                  : '私钥未加密时可留空'
              }
              onChange={(e) => setPassphrase(e.target.value)}
            />
          </Field>
        </>
      )}
      {auth === 'password' && (
        <Field label="SSH 密码" hint={usernameChanged ? '用户名已修改，请重新输入 SSH 密码。' : undefined}>
          <SecretInput
            value={password}
            required={needsPassword}
            placeholder={needsPassword ? '输入服务器登录密码' : '留空保留原密码'}
            onChange={(e) => setPassword(e.target.value)}
          />
        </Field>
      )}
      <details>
        <summary>SSH 反向隧道</summary>
        <Field label="远端回环端口" hint="仅网关模式使用。默认 17431，需在远端空闲。">
          <input
            readOnly={recovery}
            type="number"
            min="1024"
            max="65535"
            value={tunnelPort}
            required
            onChange={(e) => setTunnelPort(e.target.value)}
          />
        </Field>
        {verified && (
          <small className="inline">
            <Check />
            隧道使用已固定的主机指纹。
          </small>
        )}
      </details>
    </Dialog>
  )
}
