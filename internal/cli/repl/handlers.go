package repl

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mochow13/keen-code/internal/agentcore"

	tea "charm.land/bubbletea/v2"
	replcommands "github.com/mochow13/keen-code/internal/cli/repl/commands"
	reploutput "github.com/mochow13/keen-code/internal/cli/repl/output"
	replpermissions "github.com/mochow13/keen-code/internal/cli/repl/permissions"
	replstream "github.com/mochow13/keen-code/internal/cli/repl/stream"
	repltheme "github.com/mochow13/keen-code/internal/cli/repl/theme"
	replwidgets "github.com/mochow13/keen-code/internal/cli/repl/widgets"
)

const (
	keyEnter     = "enter"
	keyCtrlC     = "ctrl+c"
	keyCtrlD     = "ctrl+d"
	keyCtrlO     = "ctrl+o"
	keyEsc       = "esc"
	keyTab       = "tab"
	keyUp        = "up"
	keyDown      = "down"
	keyPageUp    = "pgup"
	keyPageDown  = "pgdown"
	keyHome      = "home"
	keyEnd       = "end"
	keyShiftUp   = "shift+up"
	keyShiftDown = "shift+down"
	keyLeft      = "left"
	keyRight     = "right"
)

func (m *replModel) handleLLMUsage(usage *agentcore.TokenUsage) (replModel, tea.Cmd) {
	m.recordCurrentUsage(usage)
	if m.agentCore != nil && usage != nil {
		m.agentCore.SetLastUsage(usage)
		m.contextStatus.AddUsage(usage)
		m.refreshContextStatus()
	}
	m.addTurnUsage(usage)
	return *m, m.waitForAsyncEvent()
}

func (m *replModel) handleLLMChunk(chunk string) (replModel, tea.Cmd) {
	m.stream.handler.HandleChunk(chunk)
	return *m, tea.Batch(m.afterStreamUpdate(), m.waitForAsyncEvent())
}

func (m *replModel) handleLLMReasoningChunk(chunk string) (replModel, tea.Cmd) {
	m.stream.handler.HandleReasoningChunk(chunk)
	return *m, tea.Batch(m.afterStreamUpdate(), m.waitForAsyncEvent())
}

func (m *replModel) handleSubagentActivity(activity agentcore.ToolActivity) {
	m.changes.ObserveActivity(activity)
	m.stream.handler.HandleSubagentActivity(activity)
}

func (m *replModel) drainSubagentActivity() {
	for m.subagentActivity != nil {
		select {
		case activity := <-m.subagentActivity:
			m.handleSubagentActivity(activity)
		default:
			return
		}
	}
}

func (m *replModel) handleLLMDone() (replModel, tea.Cmd) {
	m.finishSteering()
	m.drainSubagentActivity()
	m.drainSubagentUsage()
	m.flushStreamRender()
	if m.compaction.active && m.compaction.mode != compactionAutomatic {
		return m.handleCompactionDone()
	}
	m.appendResolvedAskUserSegment()
	segments := m.stream.handler.Snapshot()
	var elapsed time.Duration
	if !m.loading.startedAt.IsZero() {
		elapsed = time.Since(m.loading.startedAt)
	}
	usageLine := formatTurnUsageLine(elapsed, m.turnUsage)
	m.stopLoading()
	m.clearStreamCancel()
	m.adjustTextareaHeight()
	_, response := m.stream.handler.HandleDone()
	assistantMessage := agentcore.Message{
		Role:       agentcore.RoleAssistant,
		Content:    response,
		TurnMemory: m.consumeTurnMemory(),
	}
	m.agentCore.AppendMessage(assistantMessage)
	m.router.pendingTurns = nil
	if err := m.sessions.AppendAssistantTurn(buildAssistantTurnTranscript(segments), assistantMessage, false, ""); err != nil {
		m.handleSessionPersistenceError(err)
	}
	m.refreshContextStatus()
	m.stream.handler.AppendTranscript(m.output, segments)
	if usageLine != "" {
		m.output.AddEmptyLine()
		m.output.AddStyledLine(usageLine, repltheme.TurnMetaStyle)
	}
	m.output.AddEmptyLine()
	m.updateViewportContent()
	m.scrollToBottomIfFollowing()
	return m.drainQueuedInput()
}

func (m *replModel) handleLLMIncomplete(err error) (replModel, tea.Cmd) {
	m.finishSteering()
	steered := m.steering.sent
	m.drainSubagentUsage()
	m.flushStreamRender()
	m.clearAskUser()
	if m.compaction.active && m.compaction.mode != compactionAutomatic {
		return m.handleCompactionError(err)
	}
	segments := m.stream.handler.Snapshot()
	partialResponse := m.stream.handler.GetResponse()
	m.stopLoading()
	m.clearStreamCancel()
	turnMemory := m.consumeTurnMemory()
	m.adjustTextareaHeight()
	_, errMsg := m.stream.handler.HandleError(err)
	assistantMessage := agentcore.Message{
		Role:       agentcore.RoleAssistant,
		Content:    partialResponse,
		TurnMemory: turnMemory,
	}
	if persistErr := m.sessions.AppendAssistantTurn(buildAssistantTurnTranscript(segments), assistantMessage, false, errMsg); persistErr != nil {
		m.handleSessionPersistenceError(persistErr)
	}
	if steered {
		if assistantMessage.Content != "" || !assistantMessage.TurnMemory.IsEmpty() {
			m.agentCore.AppendMessage(assistantMessage)
		}
	} else {
		m.rememberPendingRouterTurn(assistantMessage)
	}
	m.stream.handler.AppendTranscript(m.output, segments)
	if err != nil && !errors.Is(err, context.Canceled) {
		m.output.AddError(errMsg, repltheme.ErrorStyle)
	}
	m.updateViewportContent()
	m.scrollToBottomIfFollowing()
	return m.drainQueuedInput()
}

func (m *replModel) handleLLMError(err error) (replModel, tea.Cmd) {
	hadPendingSteering := m.steering.pending != ""
	m.finishSteering()
	m.drainSubagentUsage()
	m.flushStreamRender()
	m.clearAskUser()
	if m.compaction.active && m.compaction.mode != compactionAutomatic {
		return m.handleCompactionError(err)
	}
	segments := m.stream.handler.Snapshot()
	partialResponse := m.stream.handler.GetResponse()
	m.stopLoading()
	m.clearStreamCancel()
	turnMemory := m.consumeTurnMemory()
	m.adjustTextareaHeight()
	_, errMsg := m.stream.handler.HandleError(err)
	assistantMessage := agentcore.Message{
		Role:       agentcore.RoleAssistant,
		Content:    partialResponse,
		TurnMemory: turnMemory,
	}
	if partialResponse != "" || (turnMemory != nil && !turnMemory.IsEmpty()) {
		m.agentCore.AppendMessage(assistantMessage)
		if persistErr := m.sessions.AppendAssistantTurn(buildAssistantTurnTranscript(segments), assistantMessage, false, errMsg); persistErr != nil {
			m.handleSessionPersistenceError(persistErr)
		}
	}
	m.stream.handler.AppendTranscript(m.output, segments)
	if errors.Is(err, context.Canceled) {
		m.updateViewportContent()
		m.scrollToBottomIfFollowing()
		return *m, nil
	}
	m.output.AddError(errMsg, repltheme.ErrorStyle)
	m.updateViewportContent()
	m.scrollToBottomIfFollowing()
	if hadPendingSteering {
		return m.drainQueuedInput()
	}
	return *m, nil
}

func (m *replModel) handleLLMRetry(err error, attempt int) (replModel, tea.Cmd) {
	m.flushStreamRender()
	m.stream.handler.RewindForRetry()
	m.loading.text = fmt.Sprintf("Retrying (attempt %d)...", attempt)
	m.stream.handler.SetLoadingText(m.loading.text)
	m.updateViewportContent()
	m.scrollToBottomIfFollowing()
	return *m, m.waitForAsyncEvent()
}

func (m *replModel) restoreAutomaticCompactionLoader() {
	m.compaction.active = false
	m.compaction.mode = compactionNone
	m.compaction.cancel = nil
	m.loading.text = m.turnLoadingText()
	m.stream.handler.SetLoadingText(m.loading.text)
}

func (m *replModel) handleAutoCompactionStarted(event *agentcore.AutoCompactionEvent) (replModel, tea.Cmd) {
	m.compaction.active = true
	m.compaction.mode = compactionAutomatic
	if event != nil {
		m.compaction.cancel = event.Cancel
	}
	m.loading.text = "Compacting..."
	m.stream.handler.SetLoadingText(m.loading.text)
	m.updateViewportContent()
	m.scrollToBottomIfFollowing()
	return *m, m.waitForAsyncEvent()
}

func (m *replModel) handleAutoCompactionApplied(event *agentcore.AutoCompactionEvent) (replModel, tea.Cmd) {
	if event != nil {
		m.recordCurrentUsage(event.Usage)
	}
	m.addAutoCompactionUsage(event)
	if event == nil || len(event.Replacement) == 0 {
		return m.handleAutoCompactionStopped()
	}

	m.flushStreamRender()
	segments := m.stream.handler.Snapshot()

	turnMemory := m.turn.Memory()
	checkpoint := agentcore.Message{
		Role:       agentcore.RoleAssistant,
		Content:    m.stream.handler.GetResponse(),
		TurnMemory: turnMemory,
	}

	persistedReplacement := m.agentCore.WithoutSystemMessages(event.Replacement)
	if err := m.sessions.AppendAutoCompaction(buildAssistantTurnTranscript(segments), checkpoint, persistedReplacement); err != nil {
		m.handleSessionPersistenceError(err)
		return m.handleAutoCompactionStopped()
	}

	m.turn.ResetMemory()
	lines, _, checkpointSegments := m.stream.handler.Checkpoint()
	m.agentCore.ReplaceMessages(persistedReplacement)
	m.router.pendingTurns = nil
	m.agentCore.ClearContextMetrics()
	m.refreshContextStatus()
	m.restoreAutomaticCompactionLoader()
	m.stream.handler.AppendTranscript(m.output, checkpointSegments)
	if len(lines) > 0 {
		m.output.AddEmptyLine()
	}
	m.updateViewportContent()
	m.scrollToBottomIfFollowing()
	return *m, tea.Batch(m.showNotification("Context compacted automatically."), m.waitForAsyncEvent())
}

func (m *replModel) handleAutoCompactionStopped() (replModel, tea.Cmd) {
	m.restoreAutomaticCompactionLoader()
	m.updateViewportContent()
	return *m, m.waitForAsyncEvent()
}

func finalAssistantRun(segments []replstream.Segment) string {
	return replstream.FinalAssistantRun(segments)
}

func hasNonTextActivity(segments []replstream.Segment) bool {
	return replstream.HasNonTextActivity(segments)
}

func (m *replModel) handleCompactionDone() (replModel, tea.Cmd) {
	m.flushStreamRender()
	segments := m.stream.handler.Snapshot()
	responseLines, summary := m.stream.handler.HandleDone()
	if hasNonTextActivity(segments) {
		summary = finalAssistantRun(segments)
	}
	m.compaction.active = false
	m.compaction.mode = compactionNone
	m.stopLoading()
	m.compaction.cancel = nil
	m.clearStreamCancel()
	if err := m.agentCore.ApplyCompaction(summary, m.sessions.Todos()); err != nil {
		return m.handleCompactionError(err)
	}
	m.router.pendingTurns = nil
	m.refreshContextStatus()
	m.stream.handler.AppendTranscript(m.output, segments)
	if len(responseLines) > 0 {
		m.output.AddEmptyLine()
	}
	if err := m.sessions.AppendCompaction(buildAssistantTurnTranscript(segments), m.agentCore.GetMessages(), "Context compacted."); err != nil {
		m.handleSessionPersistenceError(err)
	}
	m.adjustTextareaHeight()
	m.updateViewportContent()
	m.scrollToBottomIfFollowing()
	if input := m.takeTaskHintCompactionInput(); input != "" {
		return m.submitPrompt(input, true, false)
	}
	return m.drainQueuedInput()
}

func (m *replModel) handleCompactionError(err error) (replModel, tea.Cmd) {
	m.flushStreamRender()
	if m.stream.handler != nil && m.stream.handler.IsActive() {
		segments := m.stream.handler.Snapshot()
		responseLines, _ := m.stream.handler.HandleError(err)
		m.stream.handler.AppendTranscript(m.output, segments)
		if len(responseLines) > 0 {
			m.output.AddEmptyLine()
		}
	}
	m.compaction.active = false
	m.compaction.mode = compactionNone
	m.stopLoading()
	m.compaction.cancel = nil
	m.clearStreamCancel()
	if err != nil {
		if errors.Is(err, context.Canceled) {
			reploutput.AddCompactionCancelledStatus(m.output, "Compaction cancelled.")
		} else {
			status := "Compaction failed: " + err.Error()
			reploutput.AddCompactionErrorStatus(m.output, status)
		}
	}
	if m.takeTaskHintCompactionInput() != "" {
		m.textarea.SetValue(m.taskHint.display)
	}
	m.adjustTextareaHeight()
	m.refreshContextStatus()
	m.updateViewportContent()
	m.scrollToBottomIfFollowing()
	return m.drainQueuedInput()
}

func (m *replModel) handleToolStart(toolCall *agentcore.ToolCall) (replModel, tea.Cmd) {
	m.flushStreamRender()
	if toolCall != nil && toolCall.Name == agentcore.ToolNameAskUser {
		m.stream.handler.HandleToolStart(toolCall)
		return *m, m.waitForAsyncEvent()
	}
	if toolCall.Name == agentcore.ToolNameBash {
		command, _ := toolCall.Input["command"].(string)
		summary, _ := toolCall.Input["summary"].(string)
		m.stream.handler.HandleBashStart(command, summary)
	} else {
		m.stream.handler.HandleToolStart(toolCall)
	}
	m.updateViewportContent()
	m.scrollToBottomIfFollowing()
	return *m, m.waitForAsyncEvent()
}

func (m *replModel) handleToolEnd(toolCall *agentcore.ToolCall) (replModel, tea.Cmd) {
	m.flushStreamRender()
	m.turn.RecordToolCall(toolCall, m.stream.handler.GetResponse())
	m.changes.ObserveToolCall(toolCall)
	if m.observeTodos(toolCall) {
		m.adjustTextareaHeight()
	}
	if toolCall != nil && toolCall.Name == agentcore.ToolNameAskUser {
		m.stream.handler.HandleToolEnd(toolCall)
		return *m, m.waitForAsyncEvent()
	}
	if toolCall.Name == agentcore.ToolNameBash {
		m.stream.handler.HandleBashEnd(toolCall)
	} else {
		m.stream.handler.HandleToolEnd(toolCall)
	}
	m.loading.text = m.turnLoadingText()
	m.stream.handler.SetLoadingText(m.loading.text)
	m.updateViewportContent()
	m.scrollToBottomIfFollowing()
	return *m, m.waitForAsyncEvent()
}

// extractAtToken scans backwards from cursorPos in input to find a @<token>.
// The @ must be at the start of input or line, or preceded by a space.
// Returns the token text (without @), the start index of @, and found=true if valid.
func extractAtToken(input string, cursorPos int) (token string, startIdx int, found bool) {
	if cursorPos <= 0 || cursorPos > len(input) {
		return "", 0, false
	}
	sub := input[:cursorPos]
	atIdx := strings.LastIndex(sub, "@")
	if atIdx < 0 {
		return "", 0, false
	}
	if atIdx > 0 && input[atIdx-1] != ' ' && input[atIdx-1] != '\n' {
		return "", 0, false
	}
	tok := sub[atIdx+1:]
	if len(tok) == 0 {
		return "", 0, false
	}
	if strings.ContainsRune(tok, ' ') {
		return "", 0, false
	}
	return tok, atIdx, true
}

func (m *replModel) cursorByteOffset(input string) int {
	cursorByte := 0
	for i, ln := range strings.Split(input, "\n") {
		if i == m.textarea.Line() {
			cursorByte += m.textarea.Column()
			break
		}
		cursorByte += len(ln) + 1
	}
	return cursorByte
}

func (m *replModel) handleFileModeSelection() (replModel, tea.Cmd) {
	var item *replwidgets.SuggestionItem
	if cur := m.suggestion.Current(); cur != nil {
		item = cur
	} else if first := m.suggestion.First(); first != nil {
		item = first
	}
	isDir := false
	var newVal string
	if item != nil {
		val := m.textarea.Value()
		cursorByte := m.cursorByteOffset(val)
		if _, atIdx, found := extractAtToken(val, cursorByte); found {
			lineStart := cursorByte - m.textarea.Column()
			isDir = strings.HasSuffix(item.Name, "/")
			replacement := "@" + item.Name
			if !isDir {
				replacement += " "
			}
			newVal = val[:atIdx] + replacement + val[cursorByte:]
			m.textarea.SetValue(newVal)
			if isDir && cursorByte < len(val) {
				m.textarea.SetCursorColumn(atIdx - lineStart + len(replacement))
			} else {
				m.textarea.MoveToEnd()
			}
		}
	}
	if isDir {
		m.refreshFileSuggestions(newVal)
	} else {
		m.suggestion.Hide()
	}
	m.adjustTextareaHeight()
	return *m, nil
}

func suggestionValue(item *replwidgets.SuggestionItem) string {
	if item.Value != "" {
		return item.Value
	}
	return item.Name
}

func (m *replModel) handleSuggestionKeyMsg(keyMsg tea.KeyPressMsg) (bool, replModel, tea.Cmd) {
	switch keyMsg.String() {
	case keyEnter, keyTab:
		if m.suggestion.IsFileMode() {
			result, cmd := m.handleFileModeSelection()
			return true, result, cmd
		}
		if keyMsg.String() == keyEnter && !m.suggestion.IsModelMode() && (m.textarea.Value() == replcommands.Model || m.suggestion.Current().Name == replcommands.Model) {
			m.textarea.SetValue(replcommands.Model)
			m.suggestion.Hide()
			m.refreshSuggestions(m.textarea.Value())
			m.adjustTextareaHeight()
			return true, *m, nil
		}
		if keyMsg.String() == keyEnter && m.textarea.Value() == replcommands.Model && m.suggestion.IsModelMode() && m.suggestion.IsFirstSelected() {
			m.suggestion.Hide()
			m.adjustTextareaHeight()
			result, cmd := m.handleEnterKey()
			return true, result, cmd
		}
		if cur := m.suggestion.Current(); cur != nil {
			m.textarea.SetValue(suggestionValue(cur))
		} else if first := m.suggestion.First(); first != nil {
			m.textarea.SetValue(suggestionValue(first))
		}
		if keyMsg.String() == keyEnter {
			m.suggestion.Hide()
		} else {
			m.refreshSuggestions(m.textarea.Value())
		}
		m.adjustTextareaHeight()
		return true, *m, nil
	case keyUp, keyShiftUp:
		m.suggestion.MoveUp()
		return true, *m, nil
	case keyDown, keyShiftDown:
		m.suggestion.MoveDown()
		return true, *m, nil
	case keyEsc:
		if m.stream.handler == nil || !m.stream.handler.IsActive() {
			m.suggestion.Refresh("")
			m.adjustTextareaHeight()
			return true, *m, nil
		}
	}
	return false, *m, nil
}

func (m *replModel) handleAskUserKeyMsg(msg tea.KeyPressMsg) (replModel, tea.Cmd) {
	s := &m.askUser
	question := s.Request.Questionnaire.Questions[s.Index]
	var cmd tea.Cmd
	switch msg.String() {
	case keyCtrlC, keyEsc:
		s.Resolve(s.Requester, true)
	case keyUp:
		s.Move(-1)
	case keyDown:
		s.Move(1)
	case keyEnter:
		if s.Selected < len(question.Options) {
			if s.Answer(question.Options[s.Selected]) {
				s.Resolve(s.Requester, false)
			}
		} else if s.Editing {
			if value := s.Input.Value(); strings.TrimSpace(value) != "" && s.Answer(value) {
				s.Resolve(s.Requester, false)
			}
		} else {
			s.Editing = true
			s.Input.Focus()
		}
	default:
		if s.Editing || msg.Text != "" {
			s.Selected = len(question.Options)
			s.Editing = true
			s.Input.Focus()
			s.Input, cmd = s.Input.Update(msg)
		}
	}
	if s.Active() {
		m.stream.handler.SetAskUser(s.Card())
	} else {
		m.appendResolvedAskUserSegment()
	}
	m.updateViewportContent()
	m.scrollToBottomIfFollowing()
	return *m, cmd
}

func (m *replModel) handleAskUserPasteMsg(msg tea.PasteMsg) (replModel, tea.Cmd) {
	s := &m.askUser
	s.Selected = len(s.Request.Questionnaire.Questions[s.Index].Options)
	s.Editing = true
	s.Input.Focus()
	var cmd tea.Cmd
	s.Input, cmd = s.Input.Update(msg)
	m.stream.handler.SetAskUser(s.Card())
	m.updateViewportContent()
	m.scrollToBottomIfFollowing()
	return *m, cmd
}

func (m *replModel) handleKeyMsg(msg tea.Msg) (replModel, tea.Cmd) {
	m.flushStreamRender()
	if m.usageView != nil {
		keyMsg, ok := msg.(tea.KeyPressMsg)
		if !ok {
			return *m, nil
		}
		return m.handleUsageViewKeyMsg(keyMsg)
	}

	if m.sessionPicker != nil {
		return m.handleSessionPickerKeyMsg(msg)
	}

	if m.taskHint.active {
		return m.handleTaskHintKeyMsg(msg)
	}

	if m.modelSelection != nil {
		var cmd tea.Cmd
		m.modelSelection, cmd = m.modelSelection.Update(msg)
		m.updateViewportContent()
		return *m, cmd
	}

	if m.adversary.modelSelection != nil {
		var cmd tea.Cmd
		m.adversary.modelSelection, cmd = m.adversary.modelSelection.Update(msg)
		m.updateViewportContent()
		return *m, cmd
	}

	if m.decision.modelSelection != nil {
		var cmd tea.Cmd
		m.decision.modelSelection, cmd = m.decision.modelSelection.Update(msg)
		m.updateViewportContent()
		return *m, cmd
	}

	if m.themeSelection != nil {
		var cmd tea.Cmd
		m.themeSelection, cmd = m.themeSelection.Update(msg)
		m.updateViewportContent()
		return *m, cmd
	}

	keyMsg, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return *m, nil
	}
	if m.router.pending && (keyMsg.String() == keyEsc || keyMsg.String() == keyCtrlC || keyMsg.String() == keyCtrlD) {
		if m.router.cancel != nil {
			m.router.cancel()
		}
		m.router.pending, m.router.cancel = false, nil
		m.stopLoading()
		cancelled := "  Cancelled"
		if m.routerEnabled() {
			cancelled = "  Routing cancelled"
		}
		m.output.AddStyledLine(cancelled, repltheme.UsageHintStyle)
		m.output.AddEmptyLine()
		m.updateViewportContent()
		return m.drainQueuedInput()
	}

	if m.compaction.active && m.compaction.mode != compactionAutomatic {
		switch keyMsg.String() {
		case keyEsc:
			if m.compaction.cancel != nil {
				m.compaction.cancel()
				m.compaction.cancel = nil
			}
			return *m, nil
		case keyCtrlC, keyCtrlD:
			return *m, nil
		}
	}
	if m.compaction.mode == compactionAutomatic && keyMsg.String() == keyEsc {
		if m.compaction.cancel != nil {
			m.compaction.cancel()
			m.compaction.cancel = nil
		}
		return *m, nil
	}

	if m.stream.handler != nil && m.stream.handler.HasPendingPermission() {
		switch keyMsg.String() {
		case "up", "down", keyEnter, "ctrl+enter", keyEsc:
			return m.handlePermissionKeyMsg(keyMsg)
		}
	}

	if m.askUser.Active() {
		return m.handleAskUserKeyMsg(keyMsg)
	}

	if keyMsg.String() == keyCtrlG && m.changes.Enabled() {
		return *m, m.applyChangesResult(m.changes.Cycle())
	}

	if m.changes.Focused() && m.changes.Visible() {
		if result := m.changes.HandleKey(keyMsg); result.Handled {
			return *m, m.applyChangesResult(result)
		}
	}

	if keyMsg.String() == keyCtrlT && m.todoPanelVisible() {
		m.toggleTodoPanel()
		return *m, nil
	}

	if keyMsg.String() == keyCtrlO {
		m.toggleBashExpanded()
		return *m, nil
	}

	if m.suggestion.Visible() {
		if handled, result, cmd := m.handleSuggestionKeyMsg(keyMsg); handled {
			return result, cmd
		}
	} else if keyMsg.String() == "shift+tab" {
		m.toggleMode()
		return *m, nil
	} else if keyMsg.String() == keyTab {
		return *m, m.cycleFocus()
	}

	if !m.textarea.Focused() {
		if handled := m.handleViewportFocusKeyMsg(keyMsg); handled {
			return *m, nil
		}
		if keyMsg.Text != "" {
			cmd := m.focusInput()
			var textCmd tea.Cmd
			m.textarea, textCmd = m.textarea.Update(keyMsg)
			input := m.textarea.Value()
			m.refreshSuggestions(input)
			m.adjustTextareaHeight()
			return *m, tea.Batch(cmd, textCmd)
		}
	}

	switch keyMsg.String() {
	case "ctrl+enter":
		return m.handleQueueSteering()
	case keyEnter:
		return m.handleEnterKey()
	case keyCtrlC, keyCtrlD:
		if m.adversary.streamHandler != nil && m.adversary.streamHandler.IsActive() {
			m.cancelAdversaryStream()
			m.updateViewportContent()
			m.scrollToBottomIfFollowing()
			return *m, nil
		}
		if m.btw.streamHandler != nil && m.btw.streamHandler.IsActive() {
			m.cancelBtwStream()
			m.updateViewportContent()
			m.scrollToBottomIfFollowing()
			return *m, nil
		}
		if m.bang.active {
			m.cancelBangCommand()
			return *m, nil
		}
		if m.stream.handler != nil && m.stream.handler.IsActive() {
			m.interruptStream(interruptedPromptText)
			return m.drainQueuedInput()
		}
		if len(m.queuedInputs) > 0 {
			m.queuedInputs = nil
			m.updateViewportContent()
			m.adjustTextareaHeight()
			return *m, m.showNotification("Queue cleared")
		}
		if m.textarea.Value() != "" {
			m.textarea.Reset()
			m.adjustTextareaHeight()
			return *m, nil
		}
		m.quitting = true
		_ = m.history.Flush()
		return *m, tea.Quit
	case keyEsc:
		if m.adversary.streamHandler != nil && m.adversary.streamHandler.IsActive() {
			m.cancelAdversaryStream()
			m.updateViewportContent()
			m.scrollToBottomIfFollowing()
			return *m, nil
		}
		if m.btw.streamHandler != nil && m.btw.streamHandler.IsActive() {
			m.cancelBtwStream()
			m.updateViewportContent()
			m.scrollToBottomIfFollowing()
			return *m, nil
		}
		if m.bang.active {
			m.cancelBangCommand()
			return *m, nil
		}
		if m.stream.handler != nil && m.stream.handler.IsActive() {
			m.interruptStream(interruptedPromptText)
			return m.drainQueuedInput()
		}
		if len(m.queuedInputs) > 0 {
			m.queuedInputs = nil
			m.updateViewportContent()
			m.adjustTextareaHeight()
			return *m, m.showNotification("Queue cleared")
		}
		if m.textarea.Value() != "" {
			m.textarea.Reset()
			m.adjustTextareaHeight()
			return *m, nil
		}
		return *m, nil
	case keyUp, keyShiftUp:
		if m.isAtTopOfInput() {
			if !m.history.IsNavigating() && m.textarea.Column() > 0 {
				m.textarea.MoveToBegin()
				return *m, nil
			}
			if val, ok := m.history.NavigateUp(m.textarea.Value()); ok {
				m.textarea.SetValue(val)
				m.textarea.MoveToEnd()
				m.adjustTextareaHeight()
			}
			return *m, nil
		}
	case keyDown, keyShiftDown:
		if m.isAtBottomOfInput() {
			if val, ok := m.history.NavigateDown(); ok {
				m.textarea.SetValue(val)
				m.textarea.MoveToEnd()
				m.adjustTextareaHeight()
			}
			return *m, nil
		}
	case keyPageUp:
		m.viewport.HalfPageUp()
		m.userScrolled = !m.viewport.AtBottom()
		return *m, nil
	case keyPageDown:
		m.viewport.HalfPageDown()
		m.userScrolled = !m.viewport.AtBottom()
		return *m, nil
	case keyHome:
		m.viewport.GotoTop()
		m.userScrolled = true
		return *m, nil
	case keyEnd:
		m.viewport.GotoBottom()
		m.userScrolled = false
		return *m, nil
	}

	var cmd tea.Cmd
	m.textarea, cmd = m.textarea.Update(keyMsg)
	input := m.textarea.Value()
	m.refreshSuggestions(input)
	m.adjustTextareaHeight()
	return *m, cmd
}

func (m *replModel) refreshSuggestions(input string) {
	if input == "" {
		m.suggestion.Hide()
		return
	}
	if m.refreshFileSuggestions(input) {
		return
	}
	if strings.HasPrefix(input, replcommands.Model) && (input == replcommands.Model || strings.HasPrefix(input, replcommands.Model+" ")) {
		m.suggestion.RefreshModels(input, m.modelPairs())
		return
	}
	if strings.HasPrefix(input, "/") {
		m.suggestion.RefreshWithSkills(input, m.skillSuggestions())
	}
}

func (m *replModel) modelPairs() []string {
	if m.ctx == nil || m.ctx.registry == nil {
		return nil
	}
	pairs := []string{"router"}
	for _, provider := range m.ctx.registry.Providers {
		for _, model := range provider.Models {
			pairs = append(pairs, provider.ID+"/"+model.ID)
		}
	}
	return pairs
}

func (m *replModel) skillSuggestions() []replwidgets.SuggestionItem {
	skillList := m.agentCore.SkillSuggestions()
	items := make([]replwidgets.SuggestionItem, 0, len(skillList))
	for _, skill := range skillList {
		items = append(items, replwidgets.SuggestionItem{Name: "/" + skill.Name, Description: skill.Description})
	}
	return items
}

func (m *replModel) refreshFileSuggestions(input string) bool {
	if m.fileSearcher == nil {
		m.suggestion.Hide()
		return false
	}
	if tok, _, found := extractAtToken(input, m.cursorByteOffset(input)); found {
		paths := m.fileSearcher.Search(tok, 10)
		m.suggestion.RefreshFiles(paths)
		return true
	}
	m.suggestion.Hide()
	return false
}

func (m *replModel) interruptStream(message string) {
	m.drainSubagentUsage()
	m.flushStreamRender()
	m.clearAskUser()
	if m.stream.cancel != nil {
		m.stream.cancel()
		m.clearStreamCancel()
	}

	m.finishSteering()
	steered := m.steering.sent
	m.stopLoading()

	segments := m.stream.handler.Snapshot()
	partialResponse := m.stream.handler.GetResponse()
	turnMemory := m.consumeTurnMemory()

	m.stream.handler.HandleInterrupt()
	m.stream.handler.AppendTranscript(m.output, segments)
	m.output.AddStyledLine("\n  "+message, repltheme.InterruptedStyle)
	m.output.AddEmptyLine()

	assistantMessage := agentcore.Message{
		Role:       agentcore.RoleAssistant,
		Content:    partialResponse,
		TurnMemory: turnMemory,
	}
	if persistErr := m.sessions.AppendAssistantTurn(buildAssistantTurnTranscript(segments), assistantMessage, true, ""); persistErr != nil {
		m.handleSessionPersistenceError(persistErr)
	}
	if steered {
		if assistantMessage.Content != "" || !assistantMessage.TurnMemory.IsEmpty() {
			m.agentCore.AppendMessage(assistantMessage)
		}
	} else {
		m.rememberPendingRouterTurn(assistantMessage)
	}

	m.adjustTextareaHeight()
	m.updateViewportContent()
	m.scrollToBottomIfFollowing()
}

func (m *replModel) handleSessionPickerKeyMsg(msg tea.Msg) (replModel, tea.Cmd) {
	keyMsg, ok := msg.(tea.KeyPressMsg)
	if !ok || m.sessionPicker == nil {
		return *m, nil
	}

	switch keyMsg.String() {
	case keyUp, keyShiftUp:
		m.sessionPicker.Move(-1)
		m.updateViewportContent()
	case keyDown, keyShiftDown:
		m.sessionPicker.Move(1)
		m.updateViewportContent()
	case keyEnter:
		selected := m.sessionPicker.Current()
		if selected == nil {
			return *m, nil
		}
		loaded, err := m.sessions.Load(*selected)
		if err != nil {
			m.sessionPicker = nil
			m.handleSessionPersistenceError(err)
			m.updateViewportContent()
			m.viewport.GotoBottom()
			return *m, nil
		}
		m.replayLoadedSession(loaded)
	case keyEsc:
		m.sessionPicker = nil
		m.updateViewportContent()
		m.viewport.GotoBottom()
	}

	return *m, nil
}

func (m *replModel) handlePermissionKeyMsg(msg tea.KeyPressMsg) (replModel, tea.Cmd) {
	switch msg.String() {
	case "up":
		m.stream.handler.MovePendingCursor(-1)
		m.updateViewportContent()
		m.scrollToBottomIfFollowing()
	case "down":
		m.stream.handler.MovePendingCursor(1)
		m.updateViewportContent()
		m.scrollToBottomIfFollowing()
	case keyEnter:
		req := m.stream.handler.GetPendingPermissionRequest()
		if req == nil {
			return *m, nil
		}
		choice := m.stream.handler.GetPendingChoice()
		if choice == replpermissions.ChoiceAskWhatToDo {
			m.stream.handler.ResolvePendingPermission(replpermissions.StatusRedirected)
			m.permissionRequester.SendResponse(replpermissions.ChoiceDeny, req.ToolName)
			m.interruptStream(interruptedPromptText)
			return m.drainQueuedInput()
		}
		var status replpermissions.Status
		switch choice {
		case replpermissions.ChoiceAllow:
			status = replpermissions.StatusAllowed
		case replpermissions.ChoiceAllowSession:
			status = replpermissions.StatusAllowedSession
		case replpermissions.ChoiceDeny:
			status = replpermissions.StatusDenied
		}
		m.stream.handler.ResolvePendingPermission(status)
		m.permissionRequester.SendResponse(choice, req.ToolName)
		m.updateViewportContent()
		m.scrollToBottomIfFollowing()
	case keyEsc:
		req := m.stream.handler.GetPendingPermissionRequest()
		if req == nil {
			return *m, nil
		}
		m.stream.handler.ResolvePendingPermission(replpermissions.StatusDenied)
		m.permissionRequester.SendResponse(replpermissions.ChoiceDeny, req.ToolName)
		m.updateViewportContent()
		m.scrollToBottomIfFollowing()
	}
	return *m, nil
}

func (m replModel) handleLLMStreamMsg(msg tea.Msg) (replModel, tea.Cmd, bool) {
	if streamMsg, ok := msg.(mainStreamMsg); ok {
		if m.stream.handler == nil || m.stream.handler.EventChannel() != streamMsg.eventCh {
			return m, nil, true
		}
		if streamMsg.closed {
			msg = llmDoneMsg{}
		} else {
			switch streamMsg.event.Type {
			case agentcore.StreamEventTypeSteeringSent:
				if m.turn != nil && m.stream.handler.IsActive() {
					m.applySentSteering(streamMsg.event.Content)
				}
				return m, m.waitForAsyncEvent(), true
			case agentcore.StreamEventTypeChunk:
				msg = llmChunkMsg(streamMsg.event.Content)
			case agentcore.StreamEventTypeReasoningChunk:
				msg = llmReasoningChunkMsg(streamMsg.event.Content)
			case agentcore.StreamEventTypeDone:
				msg = llmDoneMsg{}
			case agentcore.StreamEventTypeError:
				msg = llmErrorMsg{err: streamMsg.event.Error}
			case agentcore.StreamEventTypeIncomplete:
				msg = llmIncompleteMsg{err: streamMsg.event.Error}
			case agentcore.StreamEventTypeToolStart:
				msg = llmToolStartMsg{toolCall: streamMsg.event.ToolCall}
			case agentcore.StreamEventTypeToolEnd:
				msg = llmToolEndMsg{toolCall: streamMsg.event.ToolCall}
			case agentcore.StreamEventTypeUsage:
				msg = llmUsageMsg{usage: streamMsg.event.Usage}
			case agentcore.StreamEventTypeRetry:
				msg = llmRetryMsg{err: streamMsg.event.Error, attempt: streamMsg.event.Attempt}
			case agentcore.StreamEventTypeAutoCompactionStarted:
				msg = llmAutoCompactionStartedMsg{event: streamMsg.event.AutoCompaction}
			case agentcore.StreamEventTypeAutoCompactionApplied:
				msg = llmAutoCompactionAppliedMsg{event: streamMsg.event.AutoCompaction}
			case agentcore.StreamEventTypeAutoCompactionCancelled:
				msg = llmAutoCompactionCancelledMsg{event: streamMsg.event.AutoCompaction}
			case agentcore.StreamEventTypeAutoCompactionFailed:
				msg = llmAutoCompactionFailedMsg{event: streamMsg.event.AutoCompaction}
			default:
				msg = llmDoneMsg{}
			}
		}
	}

	if updated, cmd, handled := m.handleBtwStreamMsg(msg); handled {
		return updated, cmd, true
	}

	if updated, cmd, handled := m.handleAdversaryStreamMsg(msg); handled {
		return updated, cmd, true
	}

	switch msg.(type) {
	case streamRenderMsg:
		m.flushStreamRender()
		return m, nil, true
	}

	if m.stream.handler == nil || !m.stream.handler.IsActive() {
		switch msg.(type) {
		case
			llmChunkMsg,
			llmReasoningChunkMsg,
			llmDoneMsg,
			llmIncompleteMsg,
			llmErrorMsg,
			llmRetryMsg,
			llmToolStartMsg,
			llmToolEndMsg,
			llmUsageMsg,
			llmAutoCompactionStartedMsg,
			llmAutoCompactionAppliedMsg,
			llmAutoCompactionCancelledMsg,
			llmAutoCompactionFailedMsg:
			return m, nil, true
		}
	}

	switch msg := msg.(type) {
	case llmUsageMsg:
		updated, cmd := m.handleLLMUsage(msg.usage)
		return updated, cmd, true
	case llmAutoCompactionStartedMsg:
		updated, cmd := m.handleAutoCompactionStarted(msg.event)
		return updated, cmd, true
	case llmAutoCompactionAppliedMsg:
		updated, cmd := m.handleAutoCompactionApplied(msg.event)
		return updated, cmd, true
	case llmAutoCompactionCancelledMsg:
		m.addAutoCompactionUsage(msg.event)
		updated, cmd := m.handleAutoCompactionStopped()
		return updated, cmd, true
	case llmAutoCompactionFailedMsg:
		m.addAutoCompactionUsage(msg.event)
		updated, cmd := m.handleAutoCompactionStopped()
		return updated, cmd, true
	case llmChunkMsg:
		updated, cmd := m.handleLLMChunk(string(msg))
		return updated, cmd, true
	case llmReasoningChunkMsg:
		updated, cmd := m.handleLLMReasoningChunk(string(msg))
		return updated, cmd, true
	case llmDoneMsg:
		updated, cmd := m.handleLLMDone()
		return updated, cmd, true
	case llmIncompleteMsg:
		updated, cmd := m.handleLLMIncomplete(msg.err)
		return updated, cmd, true
	case llmErrorMsg:
		updated, cmd := m.handleLLMError(msg.err)
		return updated, cmd, true
	case llmRetryMsg:
		updated, cmd := m.handleLLMRetry(msg.err, msg.attempt)
		return updated, cmd, true
	case llmToolStartMsg:
		updated, cmd := m.handleToolStart(msg.toolCall)
		return updated, cmd, true
	case llmToolEndMsg:
		updated, cmd := m.handleToolEnd(msg.toolCall)
		return updated, cmd, true
	default:
		return m, nil, false
	}
}

func (m *replModel) handleUpdateCheckMsg(msg updateCheckMsg) {
	if msg.latest == "" {
		return
	}
	m.output.AddEmptyLine()
	m.output.AddStyledLine("  Update available: v"+msg.latest, repltheme.UpdateAvailableStyle)
	m.output.AddEmptyLine()
	updateCmd := "  npm update -g keen-code\n  or\n  curl -fsSL https://raw.githubusercontent.com/mochow13/keen-code/main/scripts/install.sh | bash"
	m.output.AddStyledLine(updateCmd, repltheme.UpdateCommandStyle)
	m.output.AddEmptyLine()
	m.updateViewportContent()
	m.scrollToBottomIfFollowing()
}

func (m replModel) handleBtwStreamMsg(msg tea.Msg) (replModel, tea.Cmd, bool) {
	if m.btw.streamHandler == nil || !m.btw.streamHandler.IsActive() {
		switch msg.(type) {
		case btwChunkMsg, btwDoneMsg, btwErrorMsg, btwUsageMsg:
			return m, nil, true
		}
		return m, nil, false
	}

	switch msg := msg.(type) {
	case btwChunkMsg:
		m.btw.streamHandler.HandleChunk(string(msg))
		return m, tea.Batch(m.afterStreamUpdate(), waitForBtwEvent(m.btw.streamHandler.EventChannel())), true
	case btwUsageMsg:
		m.recordCurrentUsage(msg.usage)
		return m, waitForBtwEvent(m.btw.streamHandler.EventChannel()), true
	case btwDoneMsg:
		m.flushStreamRender()
		m.btw.segments = m.btw.streamHandler.Snapshot()
		m.btw.errorText = ""
		responseLines, _ := m.btw.streamHandler.HandleDone()
		m.btw.showSpinner = false
		m.btw.lines = responseLines
		m.updateViewportContent()
		m.scrollToBottomIfFollowing()
		return m, nil, true
	case btwErrorMsg:
		m.flushStreamRender()
		m.btw.segments = m.btw.streamHandler.Snapshot()
		m.btw.errorText = ""
		pendingLines, errMsg := m.btw.streamHandler.HandleError(msg.err)
		m.btw.showSpinner = false
		lines := pendingLines
		if msg.err != nil && !errors.Is(msg.err, context.Canceled) {
			m.btw.errorText = errMsg
			lines = append(lines, "  "+repltheme.ErrorStyle.Render(errMsg))
		}
		m.btw.lines = lines
		m.updateViewportContent()
		m.scrollToBottomIfFollowing()
		return m, nil, true
	default:
		return m, nil, false
	}
}

func (m replModel) handleAdversaryStreamMsg(msg tea.Msg) (replModel, tea.Cmd, bool) {
	if m.adversary.streamHandler == nil || !m.adversary.streamHandler.IsActive() {
		switch msg.(type) {
		case adversaryChunkMsg, adversaryDoneMsg, adversaryErrorMsg, adversaryToolStartMsg, adversaryToolEndMsg, adversaryUsageMsg:
			return m, nil, true
		}
		return m, nil, false
	}

	switch msg := msg.(type) {
	case adversaryChunkMsg:
		m.adversary.streamHandler.HandleChunk(string(msg))
		return m, tea.Batch(m.afterStreamUpdate(), waitForAdversaryEvent(m.adversary.streamHandler.EventChannel())), true
	case adversaryUsageMsg:
		if m.ctx != nil && m.ctx.globalCfg != nil {
			m.recordUsage(m.ctx.globalCfg.AdversaryProvider, m.ctx.globalCfg.AdversaryModel, msg.usage)
		}
		return m, waitForAdversaryEvent(m.adversary.streamHandler.EventChannel()), true
	case adversaryToolStartMsg:
		m.flushStreamRender()
		m.adversary.streamHandler.HandleToolStart(msg.toolCall)
		m.updateViewportContent()
		m.scrollToBottomIfFollowing()
		return m, waitForAdversaryEvent(m.adversary.streamHandler.EventChannel()), true
	case adversaryToolEndMsg:
		m.flushStreamRender()
		m.adversary.streamHandler.HandleToolEnd(msg.toolCall)
		m.updateViewportContent()
		m.scrollToBottomIfFollowing()
		return m, waitForAdversaryEvent(m.adversary.streamHandler.EventChannel()), true
	case adversaryDoneMsg:
		m.flushStreamRender()
		m.adversary.segments = m.adversary.streamHandler.Snapshot()
		m.adversary.errorText = ""
		responseLines, _ := m.adversary.streamHandler.HandleDone()
		m.adversary.showSpinner = false
		m.adversary.lines = responseLines
		m.updateViewportContent()
		m.scrollToBottomIfFollowing()
		return m, nil, true
	case adversaryErrorMsg:
		m.flushStreamRender()
		m.adversary.segments = m.adversary.streamHandler.Snapshot()
		m.adversary.errorText = ""
		pendingLines, errMsg := m.adversary.streamHandler.HandleError(msg.err)
		m.adversary.showSpinner = false
		lines := pendingLines
		if msg.err != nil && !errors.Is(msg.err, context.Canceled) {
			m.adversary.errorText = errMsg
			lines = append(lines, "  "+repltheme.ErrorStyle.Render(errMsg))
		}
		m.adversary.lines = lines
		m.updateViewportContent()
		m.scrollToBottomIfFollowing()
		return m, nil, true
	default:
		return m, nil, false
	}
}
