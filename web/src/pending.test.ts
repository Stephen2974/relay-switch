import { afterEach, expect, it, vi } from 'vitest'
import { CancelledRead, pendingRead, watchRead } from './pending'

afterEach(() => {
  vi.useRealTimers()
})

it('passes cancellation only to the tracked network operation', async () => {
  vi.useFakeTimers()
  let reject!: (reason: unknown) => void
  const cancel = vi.fn(async () => reject(new Error('internal transport information')))
  const pending = new Promise<void>((_, failure) => {
    reject = failure
  })
  const read = watchRead('workspaces/connect', Object.assign(pending, { cancel }))
  expect(pendingRead.get()).toBeUndefined()
  vi.advanceTimersByTime(500)
  const stop = pendingRead.get()!.stop!
  stop()
  stop()
  await expect(read).rejects.toBeInstanceOf(CancelledRead)
  expect(cancel).toHaveBeenCalledTimes(1)
  expect(pendingRead.get()).toBeUndefined()
})

it('does not interrupt file writes, even through an old cancel button', async () => {
  vi.useFakeTimers()
  const cancel = vi.fn(async () => {})
  const read = watchRead('providers/models', Object.assign(Promise.resolve('models'), { cancel }))
  vi.advanceTimersByTime(500)
  const stop = pendingRead.get()!.stop!
  expect(await read).toBe('models')
  const write = watchRead('switch', Object.assign(Promise.resolve('done'), { cancel }))
  vi.advanceTimersByTime(500)
  expect(pendingRead.get()).toBeUndefined()
  stop()
  expect(await write).toBe('done')
  expect(cancel).not.toHaveBeenCalled()
})
