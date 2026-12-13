import { useState } from 'react'
import { ArrowRight, KeyRound, LockKeyhole, ShieldCheck } from 'lucide-react'
import type { Actions } from './context'
import { Alert, Brand, Button, Field, SecretInput } from './ui'
import { Artwork } from './Artwork'

export function Vault({ initialized, busy, error, unlock }: {
  initialized: boolean
  unlock: (password: string) => void
} & Pick<Actions, 'busy' | 'error'>) {
  const [password, setPassword] = useState('')
  const [confirm, setConfirm] = useState('')
  const [mismatch, setMismatch] = useState(false)
  const create = !initialized
  const Icon = create ? ShieldCheck : KeyRound
  return <main className="vault-screen">
    <section className="vault">
      <div className="vault-art">
        <Brand />
        <div className="art-copy">
          <h2>Agent 配置中心</h2>
          <p>通过 SSH 部署配置，统一管理模型路由。</p>
        </div>
        <Artwork />
      </div>
      <form className="vault-form" onSubmit={event => {
        event.preventDefault()
        if (create && password !== confirm) return setMismatch(true)
        if (!busy) unlock(password)
      }}>
        <div className="vault-symbol"><Icon /></div>
        <h1>{create ? '创建本地保险库' : '解锁保险库'}</h1>
        <p>{create ? '设置主密码，加密保存服务器凭据、API 密钥和配置文件。' : '输入主密码，继续管理你的服务器和 Agent 配置。'}</p>
        <Field label="主密码"><SecretInput required minLength={8} autoComplete={create ? 'new-password' : 'current-password'}
          value={password} placeholder={create ? '至少 8 个字符' : '输入主密码'} autoFocus
          onChange={event => { setPassword(event.target.value); setMismatch(false) }} /></Field>
        {create && <Field label="确认主密码"><SecretInput value={confirm} required minLength={8}
          placeholder="再次输入主密码"
          onChange={event => { setConfirm(event.target.value); setMismatch(false) }} /></Field>}
        {(mismatch || error) && <Alert tone="error">{mismatch ? '两次输入的主密码不一致。' : error}</Alert>}
        <Button variant="primary" type="submit" loading={!!busy}>
          {busy || (create ? '创建并进入' : '解锁')} {!busy && <ArrowRight />}
        </Button>
        <small><LockKeyhole />{create ? '请妥善保管主密码，丢失后无法找回。' : '保险库保存在本机，主密码无法找回。'}</small>
      </form>
    </section>
  </main>
}
