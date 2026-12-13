import { useState } from 'react'
import { ArrowRight, Fingerprint, LockKeyhole, Moon, Monitor, Sun, SquareTerminal, Power } from 'lucide-react'
import { request } from './api'
import { useSession, type DialogSpec } from './context'
import { Alert, Button, Dialog, Field, FormButtons, SecretInput } from './ui'
import { native } from './native'

type Theme = 'light' | 'dark' | 'system'
export function applyTheme(theme: Theme) {
  document.documentElement.dataset.theme = theme
  document.documentElement.dataset.palette =
    theme === 'system'
      ? window.matchMedia?.('(prefers-color-scheme: dark)').matches
        ? 'dark'
        : 'light'
      : theme
  localStorage.setItem('relay.theme', theme)
}
export const getTheme = (): Theme => {
  const theme = localStorage.getItem('relay.theme')
  return theme === 'light' || theme === 'dark' ? theme : 'system'
}
export const toTray = () => localStorage.getItem('relay.tray') === 'true'
export const fastSwitch = () => localStorage.getItem('relay.quick') !== 'false'

export function Unlock({ then, locked = false }: { then?: DialogSpec; locked?: boolean }) {
  const { state, run, reset, replace, reload, notice, error, busy } = useSession()
  const [password, setPassword] = useState('')
  const [confirmation, setConfirmation] = useState('')
  const [remember, setRemember] = useState(false)
  const init = !state.initialized
  const [invalid, setInvalid] = useState('')
  const save = () => {
    if (!password || [...password].length < 8) return setInvalid('主密码至少需要 8 个字符。')
    if (init && confirmation !== password) return setInvalid('两次输入的主密码不一致。')
    setInvalid('')
    void run('正在解锁', async () => {
      const result = await request<{ warning?: string }>('unlock', { password, remember })
      const next = await reload()
      if (!next.unlocked) return
      setPassword('')
      setConfirmation('')
      if (then && !next.pending) replace(then)
      else reset()
      if (result.warning) notice(result.warning)
    })
  }
  const fields = (
    <>
      <Field label="主密码">
        <SecretInput
          required
          autoFocus
          minLength={8}
          maxLength={1024}
          value={password}
          placeholder={init ? '至少 8 个字符' : '输入主密码'}
          onChange={(e) => setPassword(e.target.value)}
        />
      </Field>
      {init && (
        <Field label="确认主密码">
          <SecretInput
            required
            minLength={8}
            maxLength={1024}
            placeholder="再输入一次"
            value={confirmation}
            onChange={(e) => setConfirmation(e.target.value)}
          />
        </Field>
      )}
      {state.rememberAvailable && (
        <div>
          <label className="check">
            <input type="checkbox" checked={remember} onChange={(e) => setRemember(e.target.checked)} />
            在这台电脑上自动解锁
          </label>
          {remember && (
            <small>由 Windows 当前用户保护。同一用户运行的程序也可解密，手动锁定将取消此选项。</small>
          )}
        </div>
      )}
      {invalid && <Alert tone="error">{invalid}</Alert>}
      {init && <small>请妥善保存主密码，丢失后无法找回。已存在的 Agent 配置不会自动导入。</small>}
    </>
  )
  if (locked)
    return (
      <div className="vault-screen">
        <form
          className="unlock"
          onSubmit={(e) => {
            e.preventDefault()
            if (!busy) save()
          }}
        >
          <div className="unlock-symbol">
            <LockKeyhole />
          </div>
          <h1>解锁 Relay Switch</h1>
          <p>配置和密钥保存在本机加密保险库中。</p>
          <fieldset disabled={!!busy}>{fields}</fieldset>
          {error && <Alert tone="error">{error}</Alert>}
          <Button type="submit" loading={!!busy} variant="primary" icon={ArrowRight}>
            解锁
          </Button>
        </form>
      </div>
    )
  return (
    <Dialog
      title="保护你的配置"
      subtitle="首次保存前设置主密码。Relay 会在本机加密配置、API 密钥和切换备份。"
      actions={<FormButtons label="创建并继续" icon={Fingerprint} />}
      onSubmit={save}
    >
      {fields}
    </Dialog>
  )
}

export function Settings() {
  const { state, open, mutate, notice } = useSession()
  const [theme, setTheme] = useState<Theme>(getTheme)
  const [tray, setTray] = useState(toTray)
  const [quick, setQuick] = useState(fastSwitch)
  const key = state.platform === 'darwin' ? '⌘' : 'Ctrl'
  return (
    <Dialog title="设置" subtitle={'Relay Switch  ·  v' + state.version}>
      <div className="preferences">
        <div className="pref">
          <strong>外观</strong>
          <div className="filter-row">
            {(
              [
                ['system', '跟随系统', Monitor],
                ['light', '浅色', Sun],
                ['dark', '深色', Moon],
              ] as const
            ).map(([v, name, Icon]) => (
              <button
                type="button"
                key={v}
                aria-pressed={theme === v}
                onClick={() => {
                  applyTheme(v)
                  setTheme(v)
                }}
              >
                <Icon />
                {name}
              </button>
            ))}
          </div>
        </div>
        <div className="pref">
          <div>
            <strong>本机快速切换</strong>
            <small>仅跳过已确认、内容未变且不含额外文件的本机配置预览。远端始终确认。</small>
          </div>
          <input
            type="checkbox"
            role="switch"
            checked={quick}
            aria-label="本机快速切换"
            onChange={(e) => {
              setQuick(e.target.checked)
              localStorage.setItem('relay.quick', String(e.target.checked))
            }}
          />
        </div>
        {state.platform !== 'linux' && (
          <div className="pref">
            <div>
              <strong>关闭窗口后保留在托盘</strong>
              <small>保持网关和 SSH 隧道运行，保险库继续解锁。</small>
            </div>
            <input
              type="checkbox"
              role="switch"
              checked={tray}
              aria-label="关闭窗口后保留在托盘"
              onChange={(e) => {
                const value = e.target.checked
                void native
                  .background(value)
                  .then(() => {
                    setTray(value)
                    localStorage.setItem('relay.tray', String(value))
                  })
                  .catch(() => notice('无法修改托盘设置'))
              }}
            />
          </div>
        )}
        {state.remembered && (
          <div className="pref">
            <strong>下次启动时自动解锁</strong>
            <Button onClick={() => mutate('device/forget', {}, '已取消自动解锁')}>取消自动解锁</Button>
          </div>
        )}
        <div className="pref">
          <span>快速切换</span>
          <kbd>{key} K</kbd>
        </div>
        <div className="pref">
          <span>连接服务器</span>
          <kbd>{key} Shift P</kbd>
        </div>
        <div className="pref">
          <span>刷新当前配置</span>
          <kbd>{key} R</kbd>
        </div>
        <div className="pref">
          <span>切换标签页</span>
          <kbd>{key} 1 – 6</kbd>
        </div>
        <div className="pref">
          <span>锁定保险库</span>
          <kbd>{key} L</kbd>
        </div>
      </div>
      <div className="spread">
        {state.unlocked ? (
          <Button icon={LockKeyhole} onClick={() => open({ kind: 'lock' })}>
            锁定保险库
          </Button>
        ) : (
          <Button icon={SquareTerminal} onClick={() => open({ kind: 'unlock' })}>
            初始化保险库
          </Button>
        )}
        <Button icon={Power} onClick={() => open({ kind: 'quit' })}>
          退出应用
        </Button>
      </div>
    </Dialog>
  )
}
