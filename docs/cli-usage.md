# CLI Usage

Keen Code provides slash commands (prefixed with `/`) for controlling the agent. Type `/` and press `Tab` to see command suggestions.

## Custom model configuration file

By default, Keen loads model and provider settings from `~/.keen/configs.json`. Use `--model-config <file_path>` to load a different JSON configuration file instead:

```bash
keen --model-config my-special-configs.json
keen --model-config my-special-configs.json run "Explain this project"
keen run --model-config my-special-configs.json "Explain this project"
```

The flag accepts relative or absolute paths and also works after `run`. The specified file must exist, be readable, and contain valid JSON matching Keen's model configuration format; invalid files cause startup to fail rather than fall back to the default config. Configuration changes made in the interactive CLI are saved to the selected file, leaving `~/.keen/configs.json` untouched. Other Keen data, including MCP configuration (unless overridden separately with `--mcp-config`), OAuth credentials, and sessions, still uses its normal locations.

The former `--config` flag has been renamed to `--model-config` and is no longer accepted. Use `--mcp-config` separately for MCP server configuration.

## Custom MCP configuration file

By default, Keen loads MCP servers from `~/.keen/mcp/configs.json`. Use `--mcp-config <file_path>` to select another MCP configuration file:

```bash
keen --mcp-config ./mcp-config.json
keen --mcp-config ./mcp-config.json run "Explain this project"
keen run --mcp-config ./mcp-config.json "Explain this project"
```

The flag accepts relative or absolute paths and replaces the default MCP configuration, without merging servers. A missing, unreadable, or invalid custom file causes startup to fail rather than fall back to the default. It does not change OAuth credential locations or the model configuration file selected by `--model-config`. See [MCP server configuration](mcp-servers.md#configuration-location) for the JSON format.

Both flags can be used together:

```bash
keen --model-config ./model-config.json --mcp-config ./mcp-config.json
```

## Command Reference

| Command | Description |
|---------|-------------|
| `/adversary [prompt]` | Run a second model as an adversarial critic of the main agent's work |
| `/adversary model` | Configure which provider and model acts as the adversary |
| `/btw <question>` | Ask a quick side question without adding it to the main conversation |
| `/help` | Show available commands |
| `/model` | Change provider or model |
| `/model router` | Configure and enable per-prompt model routing |
| `/router` | Show router configuration and activation status |
| `/router config` | Reconfigure simple, standard, and complex models |
| `/decision model` | Select the decision provider and model used for classification |
| `/allow-permission <tool_names...>` | Always allow these tools without prompting |
| `/reset-permission <tool_names...>` | Reset tool permissions to Keen's default mechanism |
| `/thinking <effort>` | Set thinking effort for the current model |
| `/show-thinking [on\|off]` | Show, hide, or inspect thinking token display |
| `/sessions` or `/resume` | Open the saved-session picker for the current directory |
| `/skills [list\|reload]` | List or reload skills |
| `/skills <name> [enable\|disable]` | Enable or disable a skill |
| `/<skill-name> [args...]` | Activate an enabled skill |
| `/compact [prompt]` | Compact conversation context; provide a prompt to guide what to retain |
| `/context` | Show estimated context-window usage by prompt, messages, tool definitions, and tool results |
| `/usage` | Show input, output, and cache token usage by model |
| `/cleanup` | Remove expired Keen data and trim input history |
| `/memory` or `/memory show` | Show memory file locations; `show` includes their contents |
| `/mcp [status\|connect <server>]` | Show MCP server status or connect a configured server |
| `/mode [plan\|build\|yolo]` | Show or switch the agent mode |
| `/subagents [list]` | List available subagent profiles |
| `/tool-history [full\|none]` | Show or control whether future tool outputs are retained between turns; saved to the config file |
| `/clear` or `/new` | Clear the current session and start a new one |
| `/emptyq` | Clear the input queue (works while agent is streaming) |
| `/logout` | Sign out of the current OAuth provider |
| `/exit` | Quit Keen Code |

## `/usage`

Opens a usage breakdown grouped by provider and model. The default view shows all time; use the arrow keys to switch windows. Rows are sorted by input tokens.

| Key | Action |
|-----|--------|
| `←` / `→` | Cycle through all time, last 1 day, 7 days, 30 days, 6 months, and 1 year |
| `Esc` | Close the usage view |

Usage is recorded for provider responses in interactive turns, manual and automatic compaction, `/btw`, `/adversary`, subagents, and `keen run`. The global ledger is stored at `~/.keen/usage/usage.jsonl`. Records are rolled up into per-day totals at most once per UTC day: at startup (`keen` and `keen run`) and whenever `/usage` is opened, so compaction does not depend on the view being used. Rollups older than one year are dropped. Cache reads and writes are shown separately where providers report them.

## `/adversary [prompt]`

Runs a separately-configured model as an adversarial critic of the main agent's work. The adversary reviews the full conversation and looks for problems — bugs, logic errors, security issues, faulty assumptions, risks in plans, or ideas the main agent didn't consider.

```text
/adversary
/adversary Focus on security implications
```

Behavior:

- Passes the full conversation history to the adversary model, with the main agent's turns clearly labelled so the adversary does not confuse them with its own output
- Starts fresh each invocation — previous adversary responses are not included in the context
- Has read-only tool access (`read_file`, `glob`, `grep`) — no write, edit, bash, or MCP tools
- Cannot be invoked while the main agent is streaming; the command is queued instead (see [Input Queuing](queuing.md))
- Press `Esc` to cancel an in-progress adversary response
- Rendered as a teal left-border block in the output, separate from the main conversation
- Adversary output is not added to main session history

Run `/adversary model` first to configure which model acts as the adversary.

## `/adversary model`

Opens the interactive model picker to select the provider and model used for adversary reviews. The adversary model is stored separately from the main agent model in Keen's global config.

```text
/adversary model
```

Navigation is the same as `/model`. Once configured, the adversary model persists across sessions.

## `/btw <question>`

Asks a quick side question inline without adding the question or answer to the main conversation. Use it for short clarifications that should not steer the active task.

```text
/btw What does this error mean?
```

Behavior:

- Uses up to the last 10 messages (5 user + 5 agent) as read-only context
- Runs without tool access
- Works even while the main assistant response is streaming
- Press `Esc` to cancel the stream while the response is loading
- Running `/btw` with no question shows usage help

## `/help`

Displays a formatted list of built-in slash commands with descriptions.

```text
/help
```

## `/model`

Opens an interactive model selector to change the AI provider and model. Use this command when you want to:

- Switch between providers (Anthropic, OpenAI, Google AI, Amazon Bedrock, etc.)
- Change to a different model within the same provider
- Configure API keys for a provider
- Configure an optional custom base URL for API-key providers that support it
- Sign in to OAuth providers such as Codex (ChatGPT OAuth)

```text
/model
```

Navigation:

| Key | Action |
|-----|--------|
| `↑` / `↓` or `k` / `j` | Move through provider, model, or thinking-effort lists |
| `Enter` | Select the highlighted item or confirm input |
| `Esc` | Cancel model selection |

API keys are masked while typed. If an API key already exists for the provider, press `Enter` on an empty API-key prompt to keep it.

Custom HTTP headers for a provider can be configured by editing the selected model configuration file (`~/.keen/configs.json` by default, or the file passed to `--model-config`) directly. See [`docs/ai-providers.md`](ai-providers.md#custom-headers).

## `/model router`

Use `/decision model` to configure the classifier, then `/model router` to enable per-prompt model routing. On first use, select a provider, model, and supported thinking effort for **simple**, **standard**, and **complex** tasks. Router setup lists only providers with stored API-key or OAuth credentials.

- `/model router` skips setup when all categories are already configured. `router` also appears in `/model` suggestions.
- Selecting a regular model disables routing.
- Without a decision model, Keen shows: Configure decision model with `/decision model` command to use router.

Router selections and activation persist in the selected model configuration file (`~/.keen/configs.json` by default, or the file passed to `--model-config`). Each prompt is classified before its response starts. A classification error or the five-second timeout keeps the active model and submits the prompt anyway. While enabled, the input metadata shows `<decision-provider>/<decision-model> (router)`.

Alongside the task category, the classifier reports the category **probability** and a **new-task** probability. Keen switches to the category model when the category probability is above 50% and either the new-task probability is at least 60%, or the category probability is above 80% and the category model is a more capable tier than the active one. Everything else is treated as a continuation and keeps the active model.

The new-task signal decides *whether* to switch; the category probability decides *which* model to target. A confident verdict only switches in the upgrade direction, so a continuation is never moved down to a cheaper model, and the prompt cache is only paid for when work is escalating. When the active model is not one of the router's configured models, the tier is unknown and only the new-task signal can switch.

### New-task hint

When a decision model is configured (router on or off), Keen classifies each prompt sent after the first one in a session. If the new-task probability is at least 70%, Keen asks "Moving to a new task? You can save some cost." before sending it:

- **Create a new session** starts a fresh session (like `/new`) and sends the prompt there.
- **Compact current context** runs `/compact`, then sends the prompt. If compaction fails or is cancelled, the prompt is put back in the input box.
- **Skip this time** (or `Esc`) sends the prompt in the current session.
- **Skip this session** sends the prompt and stops the hint until you switch sessions (`/new`, `/clear`, `/resume`).

## `/router`

Shows the saved provider, model, and thinking effort for each category, along with the router's activation status.

## `/router config`

Reruns router setup with existing choices preselected. Cancelling preserves the previous configuration; changes are saved only after all three categories are completed. Reconfiguration preserves the router's activation status.

## `/mode [plan|build|yolo]`

Shows or switches the agent mode. Bare `/mode` prints the current mode; `/mode <name>` switches to `plan`, `build`, or `yolo` and prints a `Mode:` status line. An invalid name prints `Usage: /mode plan|build|yolo` and keeps the current mode.

```text
/mode
/mode plan
/mode build
/mode yolo
```

Behavior:

- `build` (default) has the full tool registry with normal permission prompts.
- `plan` is read-only: write/edit tools are stripped, so the model must describe a plan first. `/mode build` exits plan mode.
- `yolo` is approval-less `build`: the full tool registry with all permission prompts skipped, including the dangerous-`bash` prompt (see [Permission System](permission-system.md)). The input area turns red as a reminder. `/mode build` exits yolo mode and restores normal prompting.
- `Shift+Tab` cycles `build` → `plan` → `yolo` → `build`.
- `/clear` and `/new` preserve the current mode.

## `/allow-permission <tool_names...>`

Always allow the listed tools without prompting. The setting is saved to `.keen/permissions.json` in the working directory and takes effect immediately.

```text
/allow-permission bash                  # Always run bash without prompting, including dangerous commands
/allow-permission write_file edit_file  # Allow multiple tools at once
```

Running `/allow-permission` with no arguments prints usage and lists the available tool names.

Notes:

- `allow-permission` bypasses the interactive prompt but the filesystem guard still applies — the agent cannot reach system directories, `.gitignore`d files, or dotfiles under `$HOME` regardless of this setting.
- For `bash`, non-dangerous commands are already auto-granted; the only effect of allowing it is suppressing the prompt for dangerous commands.
- Settings are project-scoped and do not affect other working directories.

## `/reset-permission <tool_names...>`

Removes the project-level allow setting for the listed tools, falling back to Keen's default permission mechanism.

```text
/reset-permission bash
/reset-permission write_file edit_file
```

Running `/reset-permission` with no arguments prints usage and lists the available tool names.

## `/thinking <effort>`

Sets the thinking effort level for the current model. The accepted values come from the selected model, not just the provider. If the current model does not support configurable thinking, Keen shows an error.

Common supported efforts include:

| Provider/model family | Efforts |
|-----------------------|---------|
| Anthropic Claude Opus/Fable/Sonnet | `low`, `medium`, `high`, `xhigh`, `max` |
| OpenAI GPT models | `none`, `low`, `medium`, `high`, `xhigh` (some models also support `max`) |
| Codex GPT models | `low`, `medium`, `high`, `xhigh` (some models also support `max` or `ultra`) |
| Google AI Gemini Pro | `low`, `medium`, `high` |
| Google AI Gemini Flash / Flash-Lite | `minimal`, `low`, `medium`, `high` |
| DeepSeek V4 | `disabled`, `high`, `max` |
| Amazon Bedrock Claude | varies by model; includes `low`, `medium`, `high`, `xhigh`, and `max` |
| OpenCode Go models | varies by model; examples include `enabled`/`disabled`, `adaptive`, `minimal`, `medium`, `none` through `max`, and `low`/`xhigh`/`max` |

```text
/thinking high
```

If no effort is specified, or the effort is invalid for the current model, Keen prints the valid options.

## `/show-thinking [on|off]`

Controls whether thinking/reasoning tokens are displayed in the output.

```text
/show-thinking on   # Show thinking tokens
/show-thinking off  # Hide thinking tokens
/show-thinking      # Show the current setting
```

The setting is saved in Keen's global config.

## `/sessions` / `/resume`

Opens the saved-session picker for the current working directory. Sessions are stored in `~/.keen/sessions/` and namespaced by directory.

```text
/sessions
/resume
```

Navigation:

| Key | Action |
|-----|--------|
| `↑` / `↓` or `k` / `j` | Move through sessions |
| `Enter` | Resume the highlighted session |
| `Esc` | Close the picker |

If there are no saved sessions for the directory, Keen prints a message instead of opening the picker.

## `/skills [list|reload|<name> enable|disable]`

Manages skill plugins. Without arguments, lists all available skills.

```text
/skills
/skills list              # List all skills
/skills reload            # Reload skills from disk
/skills <name> enable     # Enable a skill
/skills <name> disable    # Disable a skill
```

Skills are discovered from:

- `<working-dir>/.agents/skills/`
- `<working-dir>/.keen/skills/`
- `<working-dir>/.claude/skills/`
- `~/.agents/skills/`
- `~/.keen/skills/`
- `~/.claude/skills/`
- Bundled skills embedded in the binary

Skills are enabled by default unless disabled in the skills config.

## `/<skill-name> [args...]`

Enabled skills can be activated like slash commands:

```text
/review
/review docs/cli-usage.md
```

When a skill is activated with a slash command, Keen reads that skill's `SKILL.md`, substitutes arguments into the skill body using `$ARGUMENTS`, `$1`, `$2`, etc., and injects the processed body into the conversation as an activation message. See [`docs/skills-system.md`](skills-system.md) for the skill file format.

This is different from model-driven skill use. Enabled skills are also listed in the system prompt with their descriptions and `SKILL.md` paths, so the LLM may decide a skill is relevant and read that file itself with the `read_file` tool. In that case, the slash command was not used, no slash-command argument substitution occurs, and the skill instructions arrive through the tool result instead of a pre-injected activation message.

The persistence is also different across turns. A slash-activated skill is injected as a conversation message, so its processed instructions remain in retained conversation history. A model-read `SKILL.md` is just a tool result for the active assistant turn; after a normal turn finish, Keen replaces raw tool traffic with compact turn memory, so the next turn may need to read the skill file again if those instructions are still needed.

Skill names participate in slash-command autocomplete alongside built-in commands.

## `/compact [prompt]`

Triggers context compaction to reduce conversation history while preserving important information. Optionally includes a prompt to guide what to retain.

```text
/compact
/compact Focus on the recent API changes
```

Compaction requires an initialized LLM client. While compaction is running, press `Esc` to cancel it.

Compaction is useful when context is filling up and you want to summarize the conversation before continuing. Keen may also suggest `Try /compact` in the status line when context usage is high.

## `/clear` / `/new`

Clears the current session and starts fresh. This clears:

- Conversation history
- Turn memory
- Session state
- Session-scoped permission approvals
- Current input history state

```text
/clear
/new
```

## `/emptyq`

Clears all queued inputs. Works at any time, including while the agent is actively streaming. Shows a "Queue cleared" notification, or "Queue is empty" if there is nothing to clear.

```text
/emptyq
```

See [Input Queuing](queuing.md) for full details on how queued messages are displayed and drained.

## `/logout`

Signs out of the current OAuth provider. This is useful for providers that use browser-based OAuth, currently Codex (ChatGPT OAuth). It removes stored OAuth credentials and clears the active LLM client.

```text
/logout
```

If the current provider does not use OAuth, Keen shows an error.

## `/exit`

Quits Keen Code.

```text
/exit
```

## Input Queuing

When the agent is actively streaming a response, Keen Code queues certain inputs instead of dropping them. Queued messages appear in a preview band below the spinner and are automatically submitted one at a time as each turn completes.

**Queueable inputs:**

- Normal text prompts
- Enabled skill activations (`/<skill-name> [args]`)
- `/adversary [prompt]`

**Not queued** (rejected with a notification while busy):

- Slash commands like `/clear`, `/model`, `/compact` — these are immediate state operations
- Unknown `/`-prefixed inputs — shows "No such skill found"
- `!shell` commands — immediate shell execution

The queue holds up to **5 items**. Use `/emptyq` to clear the queue at any time, or press `Ctrl+C`/`Esc` while idle to clear it.

See [`docs/queuing.md`](queuing.md) for the full behavior specification.

## File Mentions

Use `@` mentions to reference files in prompts. Type `@` followed by part of a filename or path, then use autocomplete to insert a match.

```text
Review @docs/cli-usage.md
```

File mention autocomplete:

- Starts when `@<token>` appears at the beginning of input or after a space
- Searches for relative paths whose names contain the token
- Respects Keen's filesystem guard and ignored/blocked paths
- Inserts the selected path as `@path ` with a trailing space

## Autocomplete

Type a partial slash command and press `Tab` to see suggestions:

```text
/mo<Tab> → /model
/th<Tab> → /thinking
```

Autocomplete supports:

- Built-in slash commands, including `/btw`
- Enabled skills as slash commands
- File mentions with `@<token>`

When suggestions are visible:

| Key | Action |
|-----|--------|
| `↑` / `↓` | Move through suggestions |
| `Tab` | Accept the highlighted suggestion |
| `Enter` | Accept the highlighted suggestion |
| `Esc` | Hide suggestions when no response is streaming |

Slash-command autocomplete matches command prefixes case-insensitively. Command execution itself uses the command names shown above.

## Keyboard Shortcuts

For the Git changes side panel and full-screen diff viewer, see [Changes Panel](changes-panel.md). It covers `Ctrl+G`, panel navigation, status symbols, and turn-based change markers.

These shortcuts are available in the REPL:

| Shortcut | Action |
|----------|--------|
| `Enter` | Submit the current input |
| `Shift+Enter` | Insert a newline in the input box |
| `Ctrl+C` | Clear non-empty input; clear queued messages when idle; quit when input is empty and queue is empty; copy selected text when a selection is active |
| `Ctrl+D` | Clear non-empty input; quit when input is empty |
| `Esc` | Interrupt an active response; clear queued messages when idle; cancel an active `/btw` stream; cancel compaction/model/session pickers; hide suggestions; clear selections |
| `Tab` | Show or accept autocomplete suggestions |
| `Shift+Tab` | Cycle agent mode `build` → `plan` → `yolo` → `build` (input area turns red in yolo mode) |
| `↑` / `↓` | Navigate input history when the cursor is at the top/bottom of input; otherwise move the cursor; scroll output when history cannot move |
| `PageUp` / `PageDown` | Scroll output by a half page |
| `Home` / `End` | Jump to top/bottom of output |

## Mouse Selection

Keen supports mouse selection in the output and input areas:

| Action | Result |
|--------|--------|
| Click and drag | Select text |
| Double-click | Select word |
| Triple-click | Select line |
| `Alt`/`Ctrl` + click on a link | Open the URL in your browser |
| `Ctrl+C` / `Cmd+C` with a selection | Copy selected text |
| `Esc` | Clear selection |

## Recording Demos

Terminal session recordings (`.cast` files) can be converted to animated GIFs for documentation and demo assets:

```bash
agg --renderer fontdue --font-family "Cascadia Code" --font-size 18 --line-height 1.2 --speed 2 input.cast output.gif
```

## Headless Mode (`keen run`)

`keen run` executes a single non-interactive turn and exits. It runs the same agent loop, tools, MCP servers, and permission prompts as the interactive REPL, but prints the result to stdout instead of starting the TUI:

```bash
keen run "Summarize the changes in the working tree"
```

Piped stdin is appended to the prompt:

```bash
cat error.log | keen run "Explain this error"
```

### Flags

| Flag | Description |
|------|-------------|
| `--model-config <file_path>` | Load model and provider settings from this file instead of `~/.keen/configs.json` |
| `--mcp-config <file_path>` | Load MCP servers from this file instead of `~/.keen/mcp/configs.json`, without merging |
| `--format <text\|json>` | Output format. `text` (default) prints the final response to stdout; `json` prints a JSON object with the response, session ID, and token usage |
| `--session <id>` | Resume an existing Keen session instead of starting a new one |
| `--provider <id>` | Override the configured provider for this run |
| `--model <id>` | Override the configured model for this run |
| `--completion-signal <str>` | Exit 0 only if the response contains `<str>`; exit 2 if it is missing |
| `--tool-history <full\|none>` | Retain tool outputs between turns for this run; defaults to the configured `/tool-history` setting, else `none` |

### Progress and errors

While the turn is in flight, live text chunks and tool completion lines stream to **stderr**, so stdout stays clean for piping in both formats. Without `--mcp-config`, MCP startup failures are reported to stderr as warnings and the run continues without MCP tools. With `--mcp-config`, a missing, unreadable, or invalid selected file, or another MCP runtime startup error, causes the command to fail without falling back to the default configuration. Individual server connection or authentication failures are recorded in server status and do not abort the run.

### Completion signals

`--completion-signal` supports autonomous loops (e.g. Ralph-style harnesses): the process exits 0 when the marker is present in the response, and exits 2 (with an unprefixed stderr message) when it is missing, so the loop can decide to continue:

```bash
keen run --completion-signal "BUILD PASSED" "Fix the failing tests. End with BUILD PASSED only when the suite is green."
```
