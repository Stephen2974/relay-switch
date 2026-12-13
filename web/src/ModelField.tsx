import { useId, useState } from 'react'
import { ListFilter, RefreshCw } from 'lucide-react'
import { request } from './api'
import { useSession } from './context'
import { Button } from './ui'
import './editors.css'

type ModelFieldProps = {
  providerId: string
  value: string
  onChange: (value: string) => void
  label?: string
  listId?: string
  compact?: boolean
}

// Fetching is explicit. Typing or selecting a provider never makes a request.
// A supplied listId lets the Claude tier fields share the discovered models.
export function ModelField({
  providerId,
  value,
  onChange,
  label = '模型 ID',
  listId,
  compact,
}: ModelFieldProps) {
  const { run } = useSession()
  const [result, setResult] = useState<{ id: string; models: string[] }>()
  const models = result?.id === providerId ? result.models : undefined
  const ownId = useId()
  const list = listId || ownId
  const discover = () =>
    run('正在获取模型', async () => {
      if (!providerId) return
      const data = await request<{ models: string[] }>('providers/models', { id: providerId })
      setResult({ id: providerId, models: [...new Set(data.models || [])] })
    })
  const action = models ? '刷新模型' : '获取模型'
  return (
    <div className={'ed-model' + (compact ? ' ed-compact' : '')}>
      <div className="ed-model-input">
        <input
          required
          aria-label={label}
          value={value}
          spellCheck={false}
          maxLength={200}
          autoComplete="off"
          autoCapitalize="none"
          list={models?.length ? list : undefined}
          placeholder={compact ? '模型 ID' : '输入或获取模型 ID'}
          onChange={(event) => onChange(event.target.value)}
        />
        <Button
          icon={models ? RefreshCw : ListFilter}
          onClick={discover}
          disabled={!providerId}
          aria-label={compact ? action + ' · ' + label : action}
          title={providerId ? '向所选供应商请求可用模型列表' : '请先选择供应商'}
        >
          {!compact && action}
        </Button>
      </div>
      {models &&
        (models.length ? (
          <>
            <datalist id={list}>
              {models.map((model) => (
                <option value={model} key={model} />
              ))}
            </datalist>
            <select
              aria-label={label + ' 可用列表'}
              value={models.includes(value) ? value : ''}
              onChange={(event) => {
                if (event.target.value) onChange(event.target.value)
              }}
            >
              <option value="" disabled>
                选择模型（{models.length}）
              </option>
              {models.map((model) => (
                <option value={model} key={model}>
                  {model}
                </option>
              ))}
            </select>
          </>
        ) : (
          <small role="status">暂无模型列表，请手动输入 ID。</small>
        ))}
    </div>
  )
}
