import { useEffect, useId, useRef, useState } from 'react'
import type { ButtonHTMLAttributes, InputHTMLAttributes, ReactNode } from 'react'
import {
  AlertCircle, Check, CircleAlert, Copy, Eye, EyeOff, Info, LoaderCircle, Search, X, type LucideIcon,
} from 'lucide-react'
import { agentInfo, type Agent } from './api'
import { useSession } from './context'

export function Brand() {
  return <div className="brand"><img alt="" src="/relay.svg" width="34" height="34" />Relay</div>
}

export function Button({ variant = 'secondary', icon: Icon, loading, className, children, disabled, type = 'button', ...props }:
  ButtonHTMLAttributes<HTMLButtonElement> & {
    variant?: 'primary' | 'secondary' | 'danger' | 'ghost' | 'text'
    loading?: boolean
    icon?: LucideIcon
  }) {
  return <button type={type} className={['button', variant, className].filter(Boolean).join(' ')}
    aria-busy={!!loading} disabled={disabled || loading} {...props}>
    {loading ? <LoaderCircle className="spin" /> : Icon && <Icon />}
    {children}
  </button>
}
export function IconButton({ icon: Icon, label, className = '', ...props }:
  ButtonHTMLAttributes<HTMLButtonElement> & { icon: LucideIcon, label: string }) {
  return <button type="button" className={'icon-button ' + className} aria-label={label} title={label} {...props}><Icon /></button>
}
export function CopyButton({ value, label = '复制' }: { value: string, label?: string }) {
  const [feedback, setFeedback] = useState('')
  useEffect(() => {
    if (feedback) {
      const timer = setTimeout(() => setFeedback(''), 2200)
      return () => clearTimeout(timer)
    }
  }, [feedback])
  return <span className="copy">
    <IconButton label={label} icon={feedback === '已复制' ? Check : Copy} onClick={async () => {
      try { await navigator.clipboard.writeText(value); setFeedback('已复制') }
      catch { setFeedback('请手动复制') }
    }} />
    {feedback && <span role="status">{feedback}</span>}
  </span>
}

export function Alert({ children, tone = 'info' }: { children: ReactNode, tone?: 'warning' | 'error' | 'info' }) {
  const Icon = tone === 'info' ? Info : tone === 'error' ? AlertCircle : CircleAlert
  return <div role={tone === 'error' ? 'alert' : 'note'} className={'alert ' + tone}>
    <Icon /><div>{children}</div>
  </div>
}

export function SecretInput(props: InputHTMLAttributes<HTMLInputElement>) {
  const [visible, setVisible] = useState(false)
  return <div className="secret">
    <input autoComplete="new-password" type={visible ? 'text' : 'password'} spellCheck={false} {...props} />
    <IconButton label={visible ? '隐藏内容' : '显示内容'} icon={visible ? EyeOff : Eye}
      aria-pressed={visible} onClick={() => setVisible(v => !v)} />
  </div>
}
export function SearchField({ value, onChange, label }: { value: string, onChange: (value: string) => void, label: string }) {
  return <div className="search"><Search /><input type="search" placeholder={label} aria-label={label}
    value={value} onChange={e => onChange(e.target.value)} /></div>
}
export function Field({ label, hint, children }: { label: string, hint?: ReactNode, children: ReactNode }) {
  return <label className="field"><span>{label}</span>{children}{hint && <small>{hint}</small>}</label>
}

export function Badge({ children, tone = 'neutral' }: { children: ReactNode, tone?: 'neutral' | 'good' | 'indigo' | 'amber' | 'red' }) {
  return <span className={'badge ' + tone}>{children}</span>
}

export function AgentMark({ agent }: { agent: Agent }) {
  const glyph: Record<Agent, string> = { claude: '✳', codex: '>_', opencode: 'oc', gemini: '✦' }
  return <span className={'agent ' + agent} aria-label={agentInfo[agent].name}>{glyph[agent]}</span>
}

export function Dialog({ title, subtitle, children, wide, actions, onSubmit }: {
  title: string
  subtitle?: ReactNode
  children: ReactNode
  wide?: boolean
  actions?: ReactNode
  onSubmit?: () => void
}) {
  const ref = useRef<HTMLDialogElement>(null)
  const id = useId()
  const { busy, error, close } = useSession()
  useEffect(() => {
    const dialog = ref.current!
    if (typeof dialog.showModal === 'function') dialog.showModal()
    else dialog.setAttribute('open', '')
    return () => dialog.close?.()
  }, [])
  return <dialog className={wide ? 'wide' : ''} ref={ref} aria-labelledby={id}
    onCancel={e => { e.preventDefault(); if (!busy) close() }}>
    <form onSubmit={e => { e.preventDefault(); if (!busy) onSubmit?.() }} autoComplete="off">
      <div className="modal-head">
        <div><h2 id={id}>{title}</h2>{subtitle && <p>{subtitle}</p>}</div>
        <IconButton label="关闭" icon={X} onClick={close} disabled={!!busy} />
      </div>
      <div className="modal-body"><fieldset disabled={!!busy}>{children}</fieldset></div>
      {error && <div className="modal-error"><Alert tone="error">{error}</Alert></div>}
      {actions && <div className="modal-foot">{actions}</div>}
    </form>
  </dialog>
}
export function FormButtons({ label = '保存', danger, disabled, icon, cancel = '取消' }: {
  label?: string, danger?: boolean, disabled?: boolean, icon?: LucideIcon, cancel?: string
}) {
  const { close, busy } = useSession()
  return <>
    <Button onClick={close} disabled={!!busy}>{cancel}</Button>
    <Button type="submit" variant={danger ? 'danger' : 'primary'} icon={icon}
      loading={!!busy} disabled={disabled}>{busy || label}</Button>
  </>
}

export function Empty({ title, description, icon: Icon, children }: {
  title: string, description: string, icon: LucideIcon, children?: ReactNode
}) {
  return <div className="empty">
    <div className="empty-icon"><Icon /></div>
    <h3>{title}</h3><p>{description}</p>{children}
  </div>
}

export function PageTitle({ title, subtitle, children }: { title: string, subtitle: string, children?: ReactNode }) {
  return <header className="page-title">
    <div><h1>{title}</h1><p>{subtitle}</p></div>
    {children && <div className="actions">{children}</div>}
  </header>
}
