// The Go harness owns every listener. Never fall back to a public SDK endpoint.
import assert from 'node:assert/strict'
import Anthropic from '@anthropic-ai/sdk'
import OpenAI from 'openai'

const origin = process.argv[2]
assert.match(origin, /^http:\/\/127\.0\.0\.1:\d+$/)

const localFetch: typeof fetch = async (input, init) => {
  const url = new URL(input instanceof Request ? input.url : input)
  assert.equal(url.origin, origin)
  return fetch(input, { ...init, redirect: 'error' })
}

const options = { apiKey: 'fixture-client-key', timeout: 8000, maxRetries: 0, fetch: localFetch }
const openai = new OpenAI({ ...options, baseURL: origin + '/v1' })
const anthropic = new Anthropic({ ...options, baseURL: origin })
const messages = [{ role: 'user' as const, content: 'Hello' }]
const parameters = { type: 'object' as const, properties: { n: { type: 'number' } } }
const expectedText = '回声\u2028换行'
const expectedArguments = { n: 7 }

async function checkChat(model: string) {
  const request = {
    model,
    messages,
    tools: [{ type: 'function' as const, function: { name: 'test', parameters } }],
  }
  const json = await openai.chat.completions.create(request)
  const stream = openai.chat.completions.stream(request)
  const streamed = await stream.finalChatCompletion()
  for (const result of [json, streamed]) {
    const choice = result.choices[0]
    assert.equal(choice.finish_reason, 'tool_calls')
    assert.equal(choice.message.content, expectedText)
    const call = choice.message.tool_calls?.[0]
    assert.ok(call && call.type === 'function')
    assert.equal(call.id, 'call_1')
    assert.equal(call.function.name, 'test')
    assert.deepEqual(JSON.parse(call.function.arguments), expectedArguments)
  }
  console.log('Chat Completions ->', model, 'JSON + SSE passed')
}

async function checkResponses(model: string) {
  const request = {
    model,
    input: 'Hello',
    tools: [{ type: 'function' as const, name: 'test', parameters, strict: false }],
  }
  const json = await openai.responses.create(request)
  const stream = openai.responses.stream(request)
  const streamed = await stream.finalResponse()
  for (const result of [json, streamed]) {
    assert.equal(result.status, 'completed')
    assert.equal(result.output_text, expectedText)
    const call = result.output[1]
    assert.ok(call && call.type === 'function_call')
    assert.equal(call.call_id, 'call_1')
    assert.equal(call.name, 'test')
    assert.deepEqual(JSON.parse(call.arguments), expectedArguments)
  }
  console.log('Responses ->', model, 'JSON + SSE passed')
}

async function checkMessages(model: string) {
  const request = {
    model,
    messages,
    max_tokens: 400,
    tools: [{ name: 'test', input_schema: parameters }],
  }
  const json = await anthropic.messages.create(request)
  const stream = anthropic.messages.stream(request)
  const streamed = await stream.finalMessage()
  for (const result of [json, streamed]) {
    assert.equal(result.stop_reason, 'tool_use')
    const [text, call] = result.content
    assert.ok(text && text.type === 'text')
    assert.equal(text.text, expectedText)
    assert.ok(call && call.type === 'tool_use')
    assert.equal(call.id, 'call_1')
    assert.equal(call.name, 'test')
    assert.deepEqual(call.input, expectedArguments)
  }
  console.log('Messages ->', model, 'JSON + SSE passed')
}

for (const model of ['chat', 'openai', 'anthropic']) {
  if (model !== 'chat') await checkChat(model)
  if (model !== 'openai') await checkResponses(model)
  if (model !== 'anthropic') await checkMessages(model)
}
