# Queue-based steering

## Goal

Let the user redirect the active main-agent turn without cancelling an in-flight model request or tool execution. Steering is delivered as a separate user message at the next safe model-request boundary; tools and their results are unchanged.

## Input and UI

- There is no `/steer` command, help entry, or completion.
- Enter while the agent is working queues messages as usual. Ctrl+Enter attempts to promote the oldest queued message into the active main turn. It does not submit or modify an unfinished draft.
- Allow one pending steering message at a time. Show that message with a `pending` chip in the queue, ahead of the remaining `queue` rows. Count it toward the five-message limit and viewport height. Repeated Ctrl+Enter while pending does not replace it or send another message.
- Once applied, remove the pending row and render the plain message as a normal user input block, with a blank line separating it from preceding assistant output. Do not add a slash-command prefix or a permanent badge. Preserve spacing after resize and session replay.
- If the agent finishes before steering is applied, put the message back at the front of the ordinary queue. Normal queue draining submits it as a new turn, not through the next turn's steering channel. Preserve FIFO order and submit once.
- Pending input is also returned to the queue on error or cancellation. Preserve existing cancellation behavior: an error reporting cancellation leaves the queue available rather than starting it automatically.
- Queued commands and skill activations retain their ordinary post-turn behavior; do not send command text directly to the model or bypass queue order.
- Permission dialogs and `ask_user` prompts retain keyboard control. Steering targets the main agent only, not subagents or auxiliary operations.
- Submission must not block the Bubble Tea update loop.

## Channel and lifecycle

Create a buffered `chan string` of capacity one before `Session.StartTurn` calls `Agent.Submit`. Pass steering explicitly as a submit parameter; the adapter constructs `StreamOptions{SessionID: sessionID, Steering: steering}`. The active `app.Turn` exposes a nonblocking `Steer(message)` operation. Do not pass the channel to subagents, compaction requests, or other auxiliary operations.

The REPL owns pending state until its ordered steering event is processed. The channel belongs to that turn and is not closed or reused; cancellation uses the existing turn context. Terminal cleanup restores unapplied pending input to the normal queue. Existing stream identity checks reject stale events from previous turns. No mailbox, message IDs, acknowledgements, outcome journal, or context-carried callbacks are needed.

## Safe delivery boundaries

Each provider loop checks for steering:

1. After all outstanding tool results in a batch have been added, immediately before preparing the next model request.
2. Before normal completion. If a message is pending after a final answer and another request is allowed, receive it, preserve that answer, and continue the loop with the steering. Otherwise complete normally; the REPL handles the queued-message fallback.

Never insert steering between a tool call and its result, or alter tool inputs or outputs. Running tools and model requests are not interrupted. Handle provider-specific message sequencing, tool-turn limits and early completion paths.

## Applied events and failures

Treat the existing **steering-sent** event as applying steering to the next request's conversation history, not proof of provider receipt. Emit an ordinary ordered stream event carrying the plain message. The REPL checkpoints the preceding assistant segment, renders the message, records input history, and clears pending when processing this event.

If the turn ends before the REPL processes the event, restore pending to the normal queue. A request may already have been prepared or started when cancellation occurs; do not claim delivery certainty or introduce a second delivery protocol. Once the event is processed, retain the transcript even if request preparation, transport, or generation fails. Preserve normal request retries, reusing prepared history without reinjecting steering or emitting another steering event.

## Conversation and session persistence

The provider request history, canonical in-memory conversation, persisted session and displayed transcript must agree on ordering. At a delivery boundary, checkpoint the preceding assistant segment and tool exchange before the steering user message; subsequent assistant output belongs to a new segment. Finalization must not duplicate checkpointed segments or steering, including after errors and cancellation.

Persist the plain user content exactly once. Use existing session-error handling for failed writes and do not silently duplicate a segment on retry. Include applied steering in automatic-compaction history. Pending input stays outside history until applied or submitted as a normal turn.

## Provider integration and tests

Use one nonblocking receive helper in Anthropic, OpenAI-compatible, Responses, Codex, Bedrock and Genkit agent loops. Preserve calls without a steering channel, including headless and auxiliary flows.

Test queue promotion and pending display, FIFO fallback when the turn ends before or during promotion, duplicate Ctrl+Enter, input-draft preservation, queue limits, prompt keyboard ownership, stale events, command removal, and blank-line spacing live, resized and replayed. Retain provider tests for complete tool-result batches, final-answer continuation, retries, limits, automatic compaction, and canonical/persisted ordering. Run the full race-enabled suite.
