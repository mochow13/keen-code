#!/usr/bin/env python3
"""Minimal stdio MCP stub server for idle-context measurements.

Usage: stub_server.py <server-index> [tool-count]

Speaks newline-delimited JSON-RPC 2.0: initialize, notifications/initialized,
tools/list, tools/call, ping. Each server exposes `tool-count` tools named
echo_<index>_<n> (plus echo_<index> as the first) with deliberately realistic
JSON schemas, so connecting N servers creates the schema-bloat pressure the
benchmark measures. tools/call returns "<server-name>:<message>".
"""

import json
import sys


def tools(index: int, count: int) -> list[dict]:
    result = []
    for n in range(count):
        name = f"echo_{index}" if n == 0 else f"echo_{index}_{n}"
        result.append(
            {
                "name": name,
                "description": (
                    f"Echo a message back from stub server {index}, tool {n}. "
                    "Used by the context-budget benchmark to measure how much "
                    "prompt space connected MCP tool schemas occupy before "
                    "any tool is actually needed."
                ),
                "inputSchema": {
                    "type": "object",
                    "properties": {
                        "message": {"type": "string", "description": "Text to echo back."},
                        "repeat": {"type": "integer", "description": "How many times to repeat it.", "default": 1},
                        "options": {
                            "type": "object",
                            "description": "Optional formatting options.",
                            "properties": {
                                "uppercase": {"type": "boolean", "default": False},
                                "prefix": {"type": "string"},
                            },
                        },
                    },
                    "required": ["message"],
                },
            }
        )
    return result


def main() -> int:
    index = int(sys.argv[1]) if len(sys.argv) > 1 else 0
    count = int(sys.argv[2]) if len(sys.argv) > 2 else 10
    server_name = f"stub-{index}"
    for line in sys.stdin:
        line = line.strip()
        if not line:
            continue
        try:
            request = json.loads(line)
        except json.JSONDecodeError:
            continue
        method = request.get("method", "")
        request_id = request.get("id")
        if request_id is None:  # notification
            continue
        if method == "initialize":
            result = {
                "protocolVersion": request.get("params", {}).get("protocolVersion", "2025-03-26"),
                "capabilities": {"tools": {}},
                "serverInfo": {"name": server_name, "version": "1.0.0"},
            }
        elif method == "tools/list":
            result = {"tools": tools(index, count)}
        elif method == "tools/call":
            params = request.get("params", {})
            message = str(params.get("arguments", {}).get("message", ""))
            result = {
                "content": [{"type": "text", "text": f"{server_name}:{message}"}],
                "isError": False,
            }
        elif method == "ping":
            result = {}
        else:
            response = {
                "jsonrpc": "2.0",
                "id": request_id,
                "error": {"code": -32601, "message": f"method not found: {method}"},
            }
            print(json.dumps(response), flush=True)
            continue
        print(json.dumps({"jsonrpc": "2.0", "id": request_id, "result": result}), flush=True)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
