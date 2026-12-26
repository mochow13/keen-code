"""Local configuration isolation, not an OS sandbox or filesystem access boundary."""

import json
import os
import shutil
from pathlib import Path

INSTRUCTION_FILES = ("AGENTS.md", "CLAUDE.md", "GEMINI.md")
RUNTIME_ENV = ("PATH", "LANG", "LC_ALL", "SYSTEMROOT", "WINDIR", "SSL_CERT_FILE", "SSL_CERT_DIR", "NODE_EXTRA_CA_CERTS")


def check_ancestors(workspace):
    for parent in workspace.resolve().parents:
        for name in INSTRUCTION_FILES:
            if (parent / name).is_file():
                raise ValueError(f"workspace inherits instructions: {parent / name}")


def clean_env(root):
    env = {key: os.environ[key] for key in RUNTIME_ENV if key in os.environ}
    paths = {
        "HOME": root / "home",
        "XDG_CONFIG_HOME": root / "config",
        "XDG_DATA_HOME": root / "data",
        "XDG_CACHE_HOME": root / "cache",
        "XDG_STATE_HOME": root / "state",
        "XDG_RUNTIME_DIR": root / "run",
        "TMPDIR": root / "tmp",
        "PI_CODING_AGENT_DIR": root / "home/.pi/agent",
        "PI_CODING_AGENT_SESSION_DIR": root / "home/.pi/agent/sessions",
    }
    for key, path in paths.items():
        path.mkdir(parents=True, exist_ok=True, mode=0o700)
        env[key] = str(path)
    env.update(GIT_CONFIG_NOSYSTEM="1", GIT_CONFIG_GLOBAL=os.devnull,
               GIT_TERMINAL_PROMPT="0", PI_OFFLINE="1", PYTHONNOUSERSITE="1", NO_COLOR="1")
    return env


def write_private(path, value):
    path.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
    with open(path, "w", opener=lambda name, flags: os.open(name, flags, 0o600)) as stream:
        json.dump(value, stream)


def resolve_key(auth):
    if not auth:
        return ""
    source = auth.get("source", "env")
    if source == "env":
        key = os.environ.get(auth.get("variable", "BENCH_API_KEY"), "")
    elif source in ("keen", "opencode", "pi"):
        defaults = {"keen": ".keen/configs.json", "opencode": ".local/share/opencode/auth.json", "pi": ".pi/agent/auth.json"}
        path = Path(auth["path"]).expanduser() if auth.get("path") else Path.home() / defaults[source]
        try:
            obj = json.loads(path.read_text())
            provider = auth["provider"]
            if source == "keen":
                key = obj["providers"][provider].get("api_key", "")
            else:
                credential = obj[provider]
                if credential.get("type") not in ("api", "api_key"):
                    raise ValueError("only API-key credentials are supported")
                key = credential.get("key", "")
        except (OSError, KeyError, json.JSONDecodeError):
            raise ValueError("cannot resolve benchmark credential") from None
    else:
        raise ValueError("unknown auth source")
    if not isinstance(key, str) or not key.strip():
        raise ValueError("benchmark API key is missing")
    return key.strip()


def prepare_tool(tool, tool_cfg, model, root, key):
    env = clean_env(root)
    provider, model_id = model.get("provider", ""), model.get("model", "")
    thinking = model.get("thinking_effort", "low")
    endpoint = model.get("api_base_url", "")
    resolved_binary = shutil.which(tool_cfg["command"][0])
    binary = str(Path(resolved_binary).resolve()) if resolved_binary else tool_cfg["command"][0]
    mcp = tool_cfg.get("mcp_config", {})
    common = ["--format", "json", "--provider", "{provider}", "--model", "{model}"]
    if tool == "keen":
        config_path = root / "config/keen.json"
        write_private(config_path, {
            "active_provider": provider, "active_model": model_id, "thinking_effort": thinking,
            "providers": {provider: {"models": [model_id], "api_key": key, "base_url": endpoint}},
        })
        mcp_path = root / "config/mcp.json"
        write_private(mcp_path, {"servers": mcp.get("servers", {})})
        command = [binary, "run", "--model-config", str(config_path), "--mcp-config", str(mcp_path)] + common
        resume = command + ["--session", "{session}", "{prompt}"]
        command += ["{prompt}"]
    elif tool == "opencode":
        config_path = root / "config/opencode.json"
        settings = {"reasoningEffort": thinking}
        if endpoint:
            settings["baseURL"] = endpoint
        body = {"reasoning_effort": thinking}
        if model_id.startswith("deepseek-"):
            body["thinking"] = {"type": "enabled"}
        write_private(config_path, {
            "providers": {provider: {"settings": settings, "models": {model_id: {
                "settings": {"reasoningEffort": thinking},
                "body": body,
            }}}},
            "mcp": mcp.get("mcp", {}),
        })
        env["OPENCODE_CONFIG"] = str(config_path)
        env["OPENCODE_CONFIG_DIR"] = str(root / "config")
        write_private(root / "data/opencode/auth.json", {provider: {"type": "api", "key": key}})
        command = [binary, "--standalone", "run", "--auto", "--agent", "build", "--format", "json", "--model", "{provider_model}#" + thinking]
        resume = command + ["--session", "{session}", "{prompt}"]
        command += ["--title", "{title}", "{prompt}"]
    elif tool == "pi":
        agent_dir = Path(env["PI_CODING_AGENT_DIR"])
        write_private(agent_dir / "auth.json", {provider: {"type": "api_key", "key": key}})
        if endpoint:
            write_private(agent_dir / "models.json", {"providers": {provider: {"baseUrl": endpoint}}})
        # No discovery flags are disabled: bundled defaults remain available,
        # while the fresh agent directory excludes personal resources.
        write_private(agent_dir / "mcp.json", {"mcpServers": mcp.get("mcpServers", {})})
        command = [binary, "--print", "--approve", "--mode", "json", "--agent-dir", str(agent_dir),
                   "--session-dir", env["PI_CODING_AGENT_SESSION_DIR"], "--provider", "{provider}",
                   "--model", "{model}", "--thinking", thinking, "--session-id", "{session_id_preset}"]
        if not tool_cfg.get("mcp_config"):
            command += ["--no-mcp"]
        resume = command + ["{prompt}"]
        command += ["{prompt}"]
    else:
        raise ValueError("unknown isolated tool")
    return dict(tool_cfg, command=command, command_with_session=resume), env
