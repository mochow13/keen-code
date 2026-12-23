package repl

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	replcommands "github.com/mochow13/keen-code/internal/cli/repl/commands"
	repltheme "github.com/mochow13/keen-code/internal/cli/repl/theme"
)

const (
	maxQueuedInputs          = 5
	queueItemHorizontalSpace = 3
	minQueuedItemWidth       = 10
)

func (m *replModel) isQueueable(input string) bool {
	if !strings.HasPrefix(input, "/") {
		return true
	}
	fields := strings.Fields(strings.TrimPrefix(input, "/"))
	if len(fields) == 0 {
		return false
	}
	_, ok := m.agentCore.FindEnabledSkill(fields[0])
	return ok
}

func (m *replModel) drainQueuedInput() (replModel, tea.Cmd) {
	if len(m.queuedInputs) == 0 {
		return *m, nil
	}
	input := m.queuedInputs[0]
	m.queuedInputs = m.queuedInputs[1:]
	if input == replcommands.Adversary || strings.HasPrefix(input, replcommands.Adversary+" ") {
		m.history.Push(input)
		return m.handleAdversaryCommand(input)
	}
	return m.submitInput(input, true)
}

func (m *replModel) queuedInputCount() int {
	count := len(m.queuedInputs)
	if m.steering.pending != "" {
		count++
	}
	return count
}

func (m *replModel) queuedHeight() int {
	if m.queuedInputCount() == 0 {
		return 0
	}
	return 1 + m.queuedInputCount()
}

func (m *replModel) renderQueuedInputs() string {
	if m.queuedInputCount() == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n")
	renderItem := func(qi, status, hint string) {
		chip := repltheme.QueueChipStyle.Render(status)
		maxWidth := max(minQueuedItemWidth, m.outputWidth()-lipgloss.Width(chip)-queueItemHorizontalSpace)
		if hint != "" {
			if maxWidth-lipgloss.Width(hint)-3 >= minQueuedItemWidth {
				maxWidth -= lipgloss.Width(hint) + 3
			} else {
				hint = ""
			}
		}
		display := qi
		if idx := strings.Index(qi, "\n"); idx >= 0 {
			display = qi[:idx]
		}
		if lipgloss.Width(display) > maxWidth {
			display = ansi.Truncate(display, maxWidth-1, "…")
		}
		b.WriteString(" ")
		b.WriteString(chip)
		b.WriteString(" ")
		b.WriteString(repltheme.QueueItemStyle.Render(display))
		if hint != "" {
			b.WriteString(repltheme.FaintedStyle.Render(" · " + hint))
		}
		b.WriteString("\n")
	}
	if m.steering.pending != "" {
		renderItem(m.steering.pending, "pending", "")
	}
	for i, input := range m.queuedInputs {
		hint := ""
		if i == 0 && m.steering.pending == "" && m.turn != nil && m.stream.handler.IsActive() &&
			!m.router.pending && (!m.compaction.active || m.compaction.mode == compactionAutomatic) &&
			!strings.HasPrefix(input, "/") {
			hint = "ctrl+enter to send now"
		}
		renderItem(input, "queue", hint)
	}
	return b.String()
}
