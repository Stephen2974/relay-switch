import { useState } from 'react'
import { ListFilter } from 'lucide-react'
import { request } from './api'
import { useSession } from './context'
import { Button } from './ui'

// Discovery is deliberately opt-in. Editing a draft or changing its provider
// must not trigger an outbound request or replace a manually entered model ID.
export function ModelField({ providerId, value, onChange, label = '模型 ID' }: {
  providerId: string
  value: string
  onChange: (value: string) => void
  label?: string
}) {
  const { run } = useSession()
  const [models, setModels] = useState<string[]>()
  const discover = () => run('正在获取模型', async () => {
    const data = await request<{ models: string[] }>('providers/models', { id: providerId })
    setModels([...new Set(data.models || [])])
  })
  return <div className="model-field">
    <div className="inline">
      <input required aria-label={label} value={value} spellCheck={false} maxLength={200}
        placeholder="输入上游模型 ID" onChange={event => onChange(event.target.value)} />
      <Button icon={ListFilter} onClick={discover} disabled={!providerId}
        title={providerId ? '向所选供应商请求可用模型列表' : '请先选择供应商'}>
        {models ? '刷新模型' : '获取模型'}
      </Button>
    </div>
    {models && (models.length ?
      <select aria-label={label + ' 可用列表'} value={models.includes(value) ? value : ''}
        onChange={event => { if (event.target.value) onChange(event.target.value) }}>
        <option value="" disabled>从 {models.length} 个可用模型中选择</option>
        {models.map(model => <option value={model} key={model}>{model}</option>)}
      </select>
      : <small role="status">没有可用的模型列表，请手动输入模型 ID。</small>)}
  </div>
}
