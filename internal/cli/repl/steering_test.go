package repl

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/mochow13/keen-code/internal/agentcore"
	"github.com/mochow13/keen-code/internal/app"
	replpermissions "github.com/mochow13/keen-code/internal/cli/repl/permissions"
	"github.com/mochow13/keen-code/internal/session"
)

func steeringModel(t *testing.T, persistent bool) replModel {
	t.Helper()
	m := newTestModel()
	events := make(chan agentcore.StreamEvent)
	m.agentCore.(*mockAgentCore).ready = true
	m.agentCore.(*mockAgentCore).submitFunc = func(context.Context, string, string) (<-chan agentcore.StreamEvent, error) { return events, nil }
	if persistent {
		t.Setenv("HOME", t.TempDir())
		var err error
		m.sessions, err = app.NewSession(m.agentCore, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
	} else {
		m.sessions = app.NewSessionWithoutStore(m.agentCore)
	}
	turn, err := m.sessions.StartTurn(context.Background(), "task")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(turn.Close)
	m.turn = turn
	m.stream.cancel = turn.Close
	turn.ConfigureMemory("", true)
	m.stream.handler.Start(events, "Working...")
	m.adjustTextareaHeight()
	return m
}

func sendTestSteering(t *testing.T, m *replModel, content string) string {
	t.Helper()
	m.textarea.SetValue(content)
	updated, _ := m.handleEnterKey()
	*m = updated
	updated, _ = m.handleQueueSteering()
	*m = updated
	select {
	case message := <-m.turn.Steering:
		return message
	default:
		t.Fatal("could not receive steering")
		return ""
	}
}

func TestCtrlEnterPromotesQueuedMessage(t *testing.T) {
	m := steeringModel(t, false)
	before := m.viewport.Height()
	m.textarea.SetValue("redirect")
	m, _ = m.handleEnterKey()
	if m.steering.pending != "" || len(m.turn.Steering) != 0 || !reflect.DeepEqual(m.queuedInputs, []string{"redirect"}) {
		t.Fatal("ordinary Enter did not just queue the message")
	}
	m.textarea.SetValue("unfinished draft")
	m, _ = m.handleKeyMsg(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModCtrl})
	if m.steering.pending != "redirect" || m.textarea.Value() != "unfinished draft" || m.viewport.Height() != before-2 {
		t.Fatalf("pending=%q draft=%q height=%d before=%d", m.steering.pending, m.textarea.Value(), m.viewport.Height(), before)
	}
	if len(m.queuedInputs) != 0 || len(m.turn.Steering) != 1 {
		t.Fatalf("promoted input remained queued: queue=%v channel=%d", m.queuedInputs, len(m.turn.Steering))
	}
	if !strings.Contains(m.renderQueuedInputs(), "pending") || strings.Count(m.renderQueuedInputs(), "redirect") != 1 {
		t.Fatal("pending message not shown once in queue")
	}
	m.textarea.SetValue("ordinary input")
	m, _ = m.handleEnterKey()
	m, _ = m.handleQueueSteering()
	if m.steering.pending != "redirect" || !reflect.DeepEqual(m.queuedInputs, []string{"ordinary input"}) || len(m.turn.Steering) != 1 {
		t.Fatal("second promotion replaced pending input or reordered the queue")
	}
	m.applyWindowSize(tea.WindowSizeMsg{Width: 40, Height: 30})
	if !strings.Contains(m.renderStatusRows(), "pending") || !strings.Contains(m.renderStatusRows(), "ordinary input") {
		t.Fatal("queued input disappeared on resize")
	}
}

func TestSteeringCheckpointPersistenceAndReplay(t *testing.T) {
	m := steeringModel(t, true)
	m.stream.handler.HandleChunk("before tools")
	call := &agentcore.ToolCall{Name: "read_file", Input: map[string]any{"path": "file.go"}, Output: map[string]any{"content": "original-result"}}
	m.stream.handler.HandleToolStart(call)
	m.stream.handler.HandleToolEnd(call)
	m.turn.RecordToolCall(call, m.stream.handler.GetResponse())
	first := sendTestSteering(t, &m, "first redirect")
	m.applySentSteering(first)
	m.applySentSteering(first)
	if m.steering.pending != "" || m.stream.handler.GetResponse() != "" || !m.turn.Memory().IsEmpty() {
		t.Fatal("checkpoint did not reset the assistant segment")
	}
	m.stream.handler.HandleChunk("between redirects")
	second := sendTestSteering(t, &m, "second redirect")
	m.applySentSteering(second)
	m.stream.handler.HandleChunk("final answer")
	m, _ = m.handleLLMDone()
	live := agentcore.ToCoreMessages(m.agentCore.GetMessages())
	summaries, err := m.sessions.List()
	if err != nil || len(summaries) != 1 {
		t.Fatalf("list = %v, %v", summaries, err)
	}
	loaded, err := m.sessions.Load(summaries[0])
	if err != nil {
		t.Fatal(err)
	}
	resumed := session.BuildConversation(loaded.Events)
	liveJSON, _ := json.Marshal(live)
	resumedJSON, _ := json.Marshal(resumed)
	if string(liveJSON) != string(resumedJSON) {
		t.Fatalf("live=%s resumed=%s", liveJSON, resumedJSON)
	}
	if len(resumed) != 6 || resumed[1].TurnMemory.IsEmpty() || resumed[2].Content != "first redirect" || resumed[4].Content != "second redirect" {
		t.Fatalf("wrong history order: %#v", resumed)
	}
	replay := newSessionReplay(80, nil, "")
	for _, event := range loaded.Events {
		replay.applyEvent(event)
	}
	rendered := replay.output.Join()
	for _, needle := range []string{"first redirect", "second redirect"} {
		if strings.Count(rendered, needle) != 1 {
			t.Fatalf("replayed steering = %q", rendered)
		}
	}
}

func TestSteeringTerminalFallback(t *testing.T) {
	for _, mode := range []string{"done", "error", "incomplete", "interrupt"} {
		for _, sent := range []bool{false, true} {
			t.Run(mode+map[bool]string{true: "/sent", false: "/pending"}[sent], func(t *testing.T) {
				m := steeringModel(t, false)
				previousTurn := m.turn
				m.stream.handler.HandleChunk("preceding answer")
				if sent {
					content := sendTestSteering(t, &m, "redirect")
					m.applySentSteering(content)
				} else {
					m.queuedInputs = []string{"redirect"}
					m, _ = m.handleQueueSteering()
				}
				switch mode {
				case "done":
					m, _ = m.handleLLMDone()
				case "error":
					m, _ = m.handleLLMError(errors.New("transport failed"))
				case "incomplete":
					m, _ = m.handleLLMIncomplete(errors.New("incomplete"))
				case "interrupt":
					m.interruptStream("Interrupted")
					m, _ = m.drainQueuedInput()
				}
				if m.steering.pending != "" || m.turn == previousTurn {
					t.Fatal("terminal cleanup retained pending turn")
				}
				if sent {
					if m.turn != nil {
						t.Fatal("sent steering was submitted again")
					}
				} else {
					if m.turn == nil || len(m.turn.Steering) != 0 {
						t.Fatal("pending input did not become a normal turn")
					}
					t.Cleanup(m.turn.Close)
				}
				delivered := 0
				for _, message := range m.agentCore.GetMessages() {
					if message.Role == agentcore.RoleUser && message.Content == "redirect" {
						delivered++
					}
				}
				if delivered != 1 {
					t.Fatalf("delivered=%d sent=%v", delivered, sent)
				}
			})
		}
	}
}

func TestSteeringWaitsForEventBeforeAcceptingAnotherMessage(t *testing.T) {
	m := steeringModel(t, false)
	first := sendTestSteering(t, &m, "same text")
	m.queuedInputs = []string{"same text"}
	m, _ = m.handleQueueSteering()
	if len(m.turn.Steering) != 0 || m.steering.pending != "same text" {
		t.Fatal("accepted input before application event")
	}
	m.applySentSteering(first)
	m, _ = m.handleQueueSteering()
	if len(m.queuedInputs) != 0 {
		t.Fatalf("second promotion remained queued: %v", m.queuedInputs)
	}
	if m.steering.pending != "same text" || len(m.turn.Steering) != 1 {
		t.Fatal("did not accept next message")
	}
	second := <-m.turn.Steering
	m.applySentSteering(second)
	m.applySentSteering(second)
	m.finishSteering()
	m.finishSteering()
	count := 0
	for _, message := range m.agentCore.GetMessages() {
		if message.Role == agentcore.RoleUser && message.Content == "same text" {
			count++
		}
	}
	if count != 2 || len(m.queuedInputs) != 0 || m.steering.pending != "" {
		t.Fatalf("identical submissions duplicated or lost: count=%d queue=%v pending=%q", count, m.queuedInputs, m.steering.pending)
	}
}

func TestSteeringPersistenceFailureDoesNotDuplicateCheckpoint(t *testing.T) {
	m := steeringModel(t, true)
	summaries, err := m.sessions.List()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(summaries[0].Directory, summaries[0].Directory+"-moved"); err != nil {
		t.Fatal(err)
	}
	m.stream.handler.HandleChunk("partial")
	message := sendTestSteering(t, &m, "redirect")
	m.applySentSteering(message)
	m.applySentSteering(message)
	if !strings.Contains(m.output.Join(), "Session persistence failed") {
		t.Fatal("persistence failure was hidden")
	}
	if len(m.agentCore.GetMessages()) != 3 || m.stream.handler.GetResponse() != "" {
		t.Fatal("failed persistence duplicated or retained checkpoint")
	}
}

func TestSteeringAcrossAutomaticCompaction(t *testing.T) {
	m := steeringModel(t, true)
	m.stream.handler.HandleChunk("before compaction")
	first := sendTestSteering(t, &m, "first")
	m.applySentSteering(first)
	m.stream.handler.HandleChunk("tool-only checkpoint")
	m, _ = m.handleAutoCompactionApplied(&agentcore.AutoCompactionEvent{Replacement: []agentcore.Message{{Role: agentcore.RoleUser, Content: "compacted history"}}})
	second := sendTestSteering(t, &m, "second")
	m.applySentSteering(second)
	m.stream.handler.HandleChunk("after compaction")
	m, _ = m.handleLLMDone()
	live := agentcore.ToCoreMessages(m.agentCore.GetMessages())
	summaries, err := m.sessions.List()
	if err != nil || len(summaries) != 1 {
		t.Fatalf("list = %v, %v", summaries, err)
	}
	loaded, err := m.sessions.Load(summaries[0])
	if err != nil {
		t.Fatal(err)
	}
	if resumed := session.BuildConversation(loaded.Events); !reflect.DeepEqual(live, resumed) {
		t.Fatalf("live=%#v resumed=%#v", live, resumed)
	}
}

func TestSteeringDoesNotTakePromptKeyboardControl(t *testing.T) {
	m := steeringModel(t, false)
	m.textarea.SetValue("unfinished draft")
	m.queuedInputs = []string{"redirect"}
	m.stream.handler.HandlePermissionRequest(&replpermissions.Request{ToolName: "read_file", ResponseChan: make(chan bool, 1), Status: replpermissions.StatusPending})
	updated, _ := m.handleKeyMsg(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModCtrl})
	if updated.steering.pending != "" || updated.textarea.Value() != "unfinished draft" {
		t.Fatal("permission input was consumed as steering")
	}
	m = steeringModel(t, false)
	m.textarea.SetValue("unfinished draft")
	m.queuedInputs = []string{"redirect"}
	m.askUser = testAskUserState()
	updated, _ = m.handleKeyMsg(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModCtrl})
	if updated.steering.pending != "" || updated.textarea.Value() != "unfinished draft" {
		t.Fatal("ask_user input was consumed as steering")
	}
}

func TestSteeredInterruptedTailMatchesResumedHistory(t *testing.T) {
	for _, mode := range []string{"incomplete", "interrupt"} {
		t.Run(mode, func(t *testing.T) {
			m := steeringModel(t, true)
			m.stream.handler.HandleChunk("before steering")
			sent := sendTestSteering(t, &m, "redirect")
			m.applySentSteering(sent)
			m.stream.handler.HandleChunk("after steering")
			call := &agentcore.ToolCall{Name: "read_file", Output: map[string]any{"content": "tail result"}}
			m.stream.handler.HandleToolStart(call)
			m.stream.handler.HandleToolEnd(call)
			m.turn.RecordToolCall(call, m.stream.handler.GetResponse())
			if mode == "incomplete" {
				m, _ = m.handleLLMIncomplete(errors.New("incomplete"))
			} else {
				m.interruptStream("Interrupted")
			}
			live, _ := json.Marshal(agentcore.ToCoreMessages(m.agentCore.GetMessages()))
			summaries, err := m.sessions.List()
			if err != nil || len(summaries) != 1 {
				t.Fatalf("list = %v, %v", summaries, err)
			}
			loaded, err := m.sessions.Load(summaries[0])
			if err != nil {
				t.Fatal(err)
			}
			resumed, _ := json.Marshal(session.BuildConversation(loaded.Events))
			if string(live) != string(resumed) {
				t.Fatalf("live=%s resumed=%s", live, resumed)
			}
			if len(m.router.pendingTurns) != 0 {
				t.Fatal("steered tail would be restored a second time")
			}
		})
	}
}

func TestCtrlEnterFallbackPreservesFIFO(t *testing.T) {
	for _, finishBeforePromotion := range []bool{false, true} {
		t.Run(map[bool]string{true: "already-finished", false: "finishes-before-receive"}[finishBeforePromotion], func(t *testing.T) {
			m := steeringModel(t, false)
			previousTurn := m.turn
			previousEvents := m.stream.handler.EventChannel()
			m.queuedInputs = []string{"first", "second"}
			var submissions []string
			m.agentCore.(*mockAgentCore).submitFunc = func(_ context.Context, _, input string) (<-chan agentcore.StreamEvent, error) {
				submissions = append(submissions, input)
				return make(chan agentcore.StreamEvent), nil
			}
			if finishBeforePromotion {
				previousTurn.Close()
				m.stream.handler.HandleDone()
			}
			m, _ = m.handleKeyMsg(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModCtrl})
			if !finishBeforePromotion {
				if m.steering.pending != "first" {
					t.Fatal("message was not marked pending")
				}
				updated, _, handled := m.handleLLMStreamMsg(mainStreamMsg{eventCh: previousEvents, closed: true})
				if !handled {
					t.Fatal("completion was not handled")
				}
				m = updated
			}
			if !reflect.DeepEqual(submissions, []string{"first"}) || !reflect.DeepEqual(m.queuedInputs, []string{"second"}) {
				t.Fatalf("submissions=%v queue=%v", submissions, m.queuedInputs)
			}
			if m.turn == nil || m.turn == previousTurn || len(m.turn.Steering) != 0 || m.steering.pending != "" {
				t.Fatal("fallback did not start a normal turn with an empty steering channel")
			}
			t.Cleanup(m.turn.Close)
			if finishBeforePromotion && len(previousTurn.Steering) != 0 {
				t.Fatal("sent steering to a finished turn")
			}
			messages := m.agentCore.GetMessages()
			count := 0
			for _, message := range messages {
				if message.Content == "first" {
					count++
				}
			}
			if count != 1 {
				t.Fatalf("normal fallback user messages = %d", count)
			}
			m, _, _ = m.handleLLMStreamMsg(mainStreamMsg{eventCh: previousEvents, event: agentcore.StreamEvent{Type: agentcore.StreamEventTypeSteeringSent, Content: "first"}})
			if len(m.agentCore.GetMessages()) != len(messages) {
				t.Fatal("stale steering event duplicated fallback")
			}
		})
	}
}

func TestPendingSteeringCountsTowardQueueLimit(t *testing.T) {
	m := steeringModel(t, false)
	m.queuedInputs = []string{"first", "second", "third", "fourth", "fifth"}
	m, _ = m.handleQueueSteering()
	m.textarea.SetValue("sixth")
	m, _ = m.handleEnterKey()
	if m.queuedInputCount() != maxQueuedInputs || m.steering.pending != "first" || m.textarea.Value() != "sixth" || m.notification.text != "Queue is full" {
		t.Fatal("pending message did not count toward queue capacity")
	}
	m.finishSteering()
	m.finishSteering()
	if !reflect.DeepEqual(m.queuedInputs, []string{"first", "second", "third", "fourth", "fifth"}) {
		t.Fatalf("fallback reordered the queue: %v", m.queuedInputs)
	}
}

func TestCtrlEnterWithoutQueueLeavesDraftAlone(t *testing.T) {
	for _, active := range []bool{false, true} {
		m := newTestModel()
		if active {
			m = steeringModel(t, false)
		}
		m.textarea.SetValue("draft")
		m, cmd := m.handleKeyMsg(tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModCtrl})
		if cmd != nil || m.textarea.Value() != "draft" || m.steering.pending != "" || len(m.queuedInputs) != 0 {
			t.Fatal("ctrl+enter without a queued message changed the input")
		}
	}
}

func TestCtrlEnterLeavesQueuedCommandsForNormalSubmission(t *testing.T) {
	m := steeringModel(t, false)
	m.queuedInputs = []string{"/adversary", "next message"}
	m, _ = m.handleQueueSteering()
	if m.steering.pending != "" || len(m.turn.Steering) != 0 || !reflect.DeepEqual(m.queuedInputs, []string{"/adversary", "next message"}) {
		t.Fatal("ctrl+enter sent a command as a literal model prompt or skipped FIFO")
	}
}

func TestSteeredInputSpacingLiveResizeAndReplay(t *testing.T) {
	m := steeringModel(t, true)
	m.stream.handler.HandleChunk("output above")
	message := sendTestSteering(t, &m, "redirect")
	m.applySentSteering(message)
	assertSpacing := func(lines []string) {
		t.Helper()
		for i, line := range lines {
			if strings.Contains(ansi.Strip(line), "output above") {
				if i+1 >= len(lines) || lines[i+1] != "" {
					t.Fatalf("missing blank line after output: %q", lines)
				}
				return
			}
		}
		t.Fatalf("assistant output missing: %q", lines)
	}
	assertSpacing(m.output.GetLines())
	m.applyWindowSize(tea.WindowSizeMsg{Width: 40, Height: 30})
	assertSpacing(m.output.GetLines())
	summaries, err := m.sessions.List()
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := m.sessions.Load(summaries[0])
	if err != nil {
		t.Fatal(err)
	}
	replay := newSessionReplay(40, nil, "")
	for _, event := range loaded.Events {
		replay.applyEvent(event)
	}
	assertSpacing(replay.output.GetLines())
	if strings.Contains(m.output.Join(), "/steer") || strings.Contains(replay.output.Join(), "/steer") {
		t.Fatal("steering command leaked into transcript")
	}
	if strings.Count(ansi.Strip(m.output.Join()), "redirect") != 1 || strings.Count(ansi.Strip(replay.output.Join()), "redirect") != 1 {
		t.Fatal("steered input missing or duplicated")
	}
}
