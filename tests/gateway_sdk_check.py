# /// script
# requires-python = ">=3.11"
# dependencies = [
#   "openai==3.68.0", "anthropic==2.20.0",
#   "fastapi>=0.118,<1", "httpx>=0.28,<1", "pytest>=8,<10",
# ]
# ///
"""Optional live SDK parsers. Run `uv run tests/gateway_sdk_check.py`.

The SDKs talk directly to ASGI using an in-process transport. The gateway talks
to MockTransport. No HTTP connection is made and no real accounts are needed.
"""

import asyncio
import os
import sys
from pathlib import Path

import httpx
import httpx2
from anthropic import AsyncAnthropic
from openai import AsyncOpenAI

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from tests.test_gateway import PAIRS, TEXT, Fragmented, _result, routed


async def check(client: str, upstream: str):
    streaming = False

    def mock(_):
        if streaming:
            return httpx.Response(
                200, stream=Fragmented(upstream), headers={"Content-Type": "text/event-stream"}
            )
        return httpx.Response(200, json=_result(upstream))

    async with routed(mock, upstream) as (http, gateway, _):
        params = {"api_key": "route-secret", "http_client": http, "max_retries": 0}
        messages = [{"role": "user", "content": "Test output"}]
        if client == "anthropic":
            params["http_client"] = httpx2.AsyncClient(
                transport=httpx2.ASGITransport(app=gateway.app)
            )
            claude = AsyncAnthropic(**params, base_url="http://127.0.0.1")
            args = {"model": "primary", "max_tokens": 100, "messages": messages}
            record = await claude.messages.create(**args)
            assert record.content[0].text == TEXT and record.content[1].input == {"n": 7}
            streaming = True
            async with claude.messages.stream(**args) as events:
                message = await events.get_final_message()
                assert message.content[0].text == TEXT
                assert message.content[1].input == {"n": 7}
                assert message.stop_reason == "tool_use"
            await claude.close()
        else:
            sdk = AsyncOpenAI(**params, base_url="http://127.0.0.1/v1")
            if client == "openai":
                args = {"model": "primary", "input": "Test output"}
                record = await sdk.responses.create(**args)
                assert record.output_text == TEXT and record.output[1].arguments == '{"n":7}'
                streaming = True
                async with sdk.responses.stream(**args) as events:
                    response = await events.get_final_response()
                    assert response.output_text == TEXT
                    assert response.output[1].arguments == '{"n":7}'
                    assert response.status == "completed"
            else:
                args = {"model": "primary", "messages": messages}
                record = await sdk.chat.completions.create(**args)
                assert record.choices[0].message.content == TEXT
                streaming = True
                async with sdk.chat.completions.stream(**args) as events:
                    completion = await events.get_final_completion()
                    assert completion.choices[0].message.content == TEXT
                    assert (
                        completion.choices[0].message.tool_calls[0].function.arguments == '{"n":7}'
                    )
                    assert completion.choices[0].finish_reason == "tool_calls"
        assert gateway.stats()["requests"] == 2 and gateway.stats()["failures"] == 0
        print(f"PASS {client} -> {upstream} (JSON, SSE)")


async def main():
    for key in list(os.environ):
        if key.startswith(("ANTHROPIC_", "OPENAI_")):
            os.environ.pop(key, None)
    for client, upstream in PAIRS:
        await check(client, upstream)


if __name__ == "__main__":
    asyncio.run(main())
