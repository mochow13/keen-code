package repl

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/mochow13/keen-code/internal/agentcore"
	repltheme "github.com/mochow13/keen-code/internal/cli/repl/theme"
)

func (m *replModel) handleQueueSteering() (replModel, tea.Cmd) {
	if m.steering.pending != "" || len(m.queuedInputs) == 0 {
		return *m, nil
	}
	if (m.compaction.active && m.compaction.mode != compactionAutomatic) || m.router.pending {
		return *m, nil
	}
	if !m.stream.handler.IsActive() {
		return m.drainQueuedInput()
	}
	if m.turn == nil {
		return *m, nil
	}
	input := m.queuedInputs[0]
	if strings.HasPrefix(input, "/") {
		return *m, m.showNotification("Queued commands run after the current turn")
	}
	if err := m.turn.Steer(input); err != nil {
		return *m, nil
	}
	m.steering.pending = input
	m.queuedInputs = m.queuedInputs[1:]
	m.adjustTextareaHeight()
	return *m, nil
}

func (m *replModel) applySentSteering(content string) {
	if m.turn == nil || m.steering.pending == "" || m.steering.pending != content {
		return
	}
	m.flushStreamRender()
	m.appendResolvedAskUserSegment()
	segments := m.stream.handler.Snapshot()
	checkpoint := agentcore.Message{Role: agentcore.RoleAssistant, Content: m.stream.handler.GetResponse(), TurnMemory: m.turn.Memory()}
	if err := m.sessions.AppendSteering(buildAssistantTurnTranscript(segments), checkpoint, content); err != nil {
		m.handleSessionPersistenceError(err)
	}
	m.restorePendingRouterTurns()
	if checkpoint.Content != "" || !checkpoint.TurnMemory.IsEmpty() {
		m.agentCore.AppendMessage(checkpoint)
	}
	m.agentCore.AppendMessage(agentcore.Message{Role: agentcore.RoleUser, Content: content})
	m.history.Push(content)
	m.turn.ResetMemory()
	_, _, segments = m.stream.handler.Checkpoint()
	m.stream.handler.AppendTranscript(m.output, segments)
	m.output.AddEmptyLine()
	m.output.AddUserInput(content, repltheme.PromptStyle)
	m.steering.sent = true
	m.steering.pending = ""
	m.adjustTextareaHeight()
	m.updateViewportContent()
	m.scrollToBottomIfFollowing()
}

func (m *replModel) finishSteering() {
	if m.steering.pending != "" {
		m.queuedInputs = append([]string{m.steering.pending}, m.queuedInputs...)
		m.steering.pending = ""
	}
	m.adjustTextareaHeight()
}
