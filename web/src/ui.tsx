import { useEffect, useId, useRef, useState, useSyncExternalStore } from 'react'
import type { ButtonHTMLAttributes, InputHTMLAttributes, KeyboardEvent, ReactNode } from 'react'
import {
  AlertCircle,
  Check,
  CircleAlert,
  Copy,
  Eye,
  EyeOff,
  Info,
  LoaderCircle,
  Search,
  X,
  type LucideIcon,
} from 'lucide-react'
import { agentInfo, type Agent } from './api'
import { useSession } from './context'
import { pendingRead } from './pending'

export function Brand() {
  return (
    <div className="brand">
      <img alt="" src="/relay.svg" width="34" height="34" />
      Relay
    </div>
  )
}

export function Button({
  variant = 'secondary',
  icon: Icon,
  loading,
  className,
  children,
  disabled,
  type = 'button',
  ...props
}: ButtonHTMLAttributes<HTMLButtonElement> & {
  variant?: 'primary' | 'secondary' | 'danger' | 'ghost' | 'text'
  loading?: boolean
  icon?: LucideIcon
}) {
  return (
    <button
      type={type}
      className={['button', variant, className].filter(Boolean).join(' ')}
      aria-busy={!!loading}
      disabled={disabled || loading}
      {...props}
    >
      {loading ? <LoaderCircle className="spin" /> : Icon && <Icon />}
      {children}
    </button>
  )
}
export function IconButton({
  icon: Icon,
  label,
  className = '',
  ...props
}: ButtonHTMLAttributes<HTMLButtonElement> & { icon: LucideIcon; label: string }) {
  return (
    <button type="button" className={'icon-button ' + className} aria-label={label} title={label} {...props}>
      <Icon />
    </button>
  )
}
export function CopyButton({ value, label = '复制' }: { value: string; label?: string }) {
  const [feedback, setFeedback] = useState('')
  useEffect(() => {
    if (feedback) {
      const timer = setTimeout(() => setFeedback(''), 2200)
      return () => clearTimeout(timer)
    }
  }, [feedback])
  return (
    <span className="copy">
      <IconButton
        label={label}
        icon={feedback === '已复制' ? Check : Copy}
        onClick={async () => {
          try {
            await navigator.clipboard.writeText(value)
            setFeedback('已复制')
          } catch {
            setFeedback('请手动复制')
          }
        }}
      />
      {feedback && <span role="status">{feedback}</span>}
    </span>
  )
}

export function Alert({
  children,
  tone = 'info',
}: {
  children: ReactNode
  tone?: 'warning' | 'error' | 'info'
}) {
  const Icon = tone === 'info' ? Info : tone === 'error' ? AlertCircle : CircleAlert
  return (
    <div role={tone === 'error' ? 'alert' : 'note'} className={'alert ' + tone}>
      <Icon />
      <div>{children}</div>
    </div>
  )
}

export function SecretInput(props: InputHTMLAttributes<HTMLInputElement>) {
  const [visible, setVisible] = useState(false)
  return (
    <div className="secret">
      <input autoComplete="new-password" type={visible ? 'text' : 'password'} spellCheck={false} {...props} />
      <IconButton
        label={visible ? '隐藏内容' : '显示内容'}
        icon={visible ? EyeOff : Eye}
        aria-pressed={visible}
        onClick={() => setVisible((v) => !v)}
      />
    </div>
  )
}
export function SearchField({
  value,
  onChange,
  label,
}: {
  value: string
  onChange: (value: string) => void
  label: string
}) {
  return (
    <div className="search">
      <Search />
      <input
        type="search"
        placeholder={label}
        aria-label={label}
        value={value}
        onChange={(e) => onChange(e.target.value)}
      />
    </div>
  )
}
export function Field({ label, hint, children }: { label: string; hint?: ReactNode; children: ReactNode }) {
  return (
    <label className="field">
      <span>{label}</span>
      {children}
      {hint && <small>{hint}</small>}
    </label>
  )
}

export function Badge({
  children,
  tone = 'neutral',
}: {
  children: ReactNode
  tone?: 'neutral' | 'good' | 'indigo' | 'amber' | 'red'
}) {
  return <span className={'badge ' + tone}>{children}</span>
}

export function AgentMark({ agent }: { agent: Agent }) {
  const uid = useId().replaceAll(':', '')
  const mark =
    agent === 'claude' ? (
      <>
        <g stroke="#d86f47" strokeLinecap="round">
          {Array.from({ length: 13 }, (_, i) => (
            <line
              key={i}
              x1="18"
              y1="17"
              x2="18"
              y2={3 + (i % 3)}
              strokeWidth={i % 2 ? 3.1 : 3.6}
              transform={'rotate(' + ((i * 360) / 13 + 4) + ' 18 18)'}
            />
          ))}
        </g>
      </>
    ) : agent === 'codex' ? (
      <>
        <defs>
          <linearGradient id={uid} x2="0.35" y2="1">
            <stop stopColor="#ae9dff" />
            <stop offset="1" stopColor="#395efa" />
          </linearGradient>
        </defs>
        <path
          d="M9 5Q12 1 18 3Q23 1 27 6Q34 8 33 15Q37 21 31 26Q30 32 23 32Q17 36 12 32Q5 32 4 25Q-1 21 3 15Q2 8 9 5"
          fill={'url(#' + uid + ')'}
        />
        <path
          d="M11 12l5 6-5 6m8-1h6"
          fill="none"
          stroke="white"
          strokeWidth="2.6"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
      </>
    ) : agent === 'gemini' ? (
      <>
        <defs>
          <linearGradient id={uid} x1="0.8" y1="0" x2="0.25" y2="1">
            <stop stopColor="#db5a65" />
            <stop offset=".27" stopColor="#a472c9" />
            <stop offset=".55" stopColor="#527fea" />
            <stop offset="1" stopColor="#36baf1" />
          </linearGradient>
        </defs>
        <path
          d="M18 0C19.3 10 25.8 16.8 36 18 25.8 19.2 19.3 26 18 36 16.7 26 10.2 19.2 0 18 10.2 16.8 16.7 10 18 0"
          fill={'url(#' + uid + ')'}
        />
      </>
    ) : (
      <>
        <path fill="currentColor" fillRule="evenodd" d="M5 3h26v30H5zm6 6v18h14V9z" />
        <path fill="currentColor" opacity=".26" d="M11 15h14v12H11z" />
      </>
    )
  return (
    <svg className={'agent ' + agent} role="img" aria-label={agentInfo[agent].name} viewBox="0 0 36 36">
      {mark}
    </svg>
  )
}

export function ReadProgress() {
  const pending = useSyncExternalStore(pendingRead.subscribe, pendingRead.get)
  if (!pending) return null
  return (
    <div className="read-progress">
      <span className="inline" role="status">
        <LoaderCircle className="spin" />
        {pending.label}
      </span>
      <Button onClick={pending.stop} disabled={!pending.stop}>
        {pending.stop ? '取消操作' : '正在取消'}
      </Button>
    </div>
  )
}

// Arrow keys move between the search box and the active choices. Never
// interpret keystrokes in nested model editors or action buttons as picks.
function pickerKey(e: KeyboardEvent<HTMLFormElement>) {
  if (
    e.nativeEvent.isComposing ||
    e.nativeEvent.keyCode === 229 ||
    e.altKey ||
    e.ctrlKey ||
    e.metaKey ||
    e.shiftKey
  )
    return
  if (!['ArrowDown', 'ArrowUp', 'Enter'].includes(e.key)) return
  const input = e.currentTarget.querySelector<HTMLInputElement>('input[type="search"]')
  if (!input) return
  const rows = Array.from(e.currentTarget.querySelectorAll<HTMLButtonElement>('button.pick-row'))
  if (e.target !== input && !rows.some((button) => button === e.target)) return
  if (e.key === 'Enter') {
    if (e.target !== input && !e.repeat) return
    e.preventDefault()
    if (
      !e.repeat &&
      input.value.trim() &&
      !e.currentTarget.querySelector('.provider-choice') &&
      rows.length === 1 &&
      rows[0].matches(':enabled')
    )
      rows[0].click()
    return
  }
  const stops = [input, ...rows.filter((button) => button.matches(':enabled'))]
  const current = stops.findIndex((element) => element === e.target)
  if (current < 0 || stops.length === 1) return
  e.preventDefault()
  stops[(current + (e.key === 'ArrowDown' ? 1 : -1) + stops.length) % stops.length].focus()
}

export function Dialog({
  title,
  subtitle,
  children,
  wide,
  actions,
  onSubmit,
  picker,
}: {
  title: string
  subtitle?: ReactNode
  children: ReactNode
  wide?: boolean
  actions?: ReactNode
  onSubmit?: () => void
  picker?: boolean
}) {
  const ref = useRef<HTMLDialogElement>(null)
  const id = useId()
  const { busy, error, close } = useSession()
  useEffect(() => {
    const dialog = ref.current!
    if (typeof dialog.showModal === 'function') dialog.showModal()
    else dialog.setAttribute('open', '')
    if (picker) dialog.querySelector<HTMLInputElement>('input[type="search"]')?.focus()
    return () => dialog.close?.()
  }, [picker])
  return (
    <dialog
      className={wide ? 'wide' : ''}
      ref={ref}
      aria-labelledby={id}
      onCancel={(e) => {
        e.preventDefault()
        if (!busy) close()
        else pendingRead.get()?.stop?.()
      }}
    >
      <form
        onKeyDown={picker ? pickerKey : undefined}
        onSubmit={(e) => {
          e.preventDefault()
          if (!busy) onSubmit?.()
        }}
        autoComplete="off"
      >
        <div className="modal-head">
          <div>
            <h2 id={id}>{title}</h2>
            {subtitle && <p>{subtitle}</p>}
          </div>
          <IconButton label="关闭" icon={X} onClick={close} disabled={!!busy} />
        </div>
        <div className="modal-body">
          <fieldset disabled={!!busy}>{children}</fieldset>
        </div>
        <ReadProgress />
        {error && (
          <div className="modal-error">
            <Alert tone="error">{error}</Alert>
          </div>
        )}
        {actions && <div className="modal-foot">{actions}</div>}
      </form>
    </dialog>
  )
}
export function FormButtons({
  label = '保存',
  danger,
  disabled,
  icon,
  cancel = '取消',
}: {
  label?: string
  danger?: boolean
  disabled?: boolean
  icon?: LucideIcon
  cancel?: string
}) {
  const { close, busy } = useSession()
  return (
    <>
      <Button onClick={close} disabled={!!busy}>
        {cancel}
      </Button>
      <Button
        type="submit"
        variant={danger ? 'danger' : 'primary'}
        icon={icon}
        loading={!!busy}
        disabled={disabled}
      >
        {busy || label}
      </Button>
    </>
  )
}

export function Empty({
  title,
  description,
  icon: Icon,
  children,
}: {
  title: string
  description: string
  icon: LucideIcon
  children?: ReactNode
}) {
  return (
    <div className="empty">
      <div className="empty-icon">
        <Icon />
      </div>
      <h3>{title}</h3>
      <p>{description}</p>
      {children}
    </div>
  )
}

export function PageTitle({
  title,
  subtitle,
  children,
}: {
  title: string
  subtitle: string
  children?: ReactNode
}) {
  return (
    <header className="page-title">
      <div>
        <h1>{title}</h1>
        <p>{subtitle}</p>
      </div>
      {children && <div className="actions">{children}</div>}
    </header>
  )
}
