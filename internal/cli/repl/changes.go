package repl

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/mochow13/keen-code/internal/cli/repl/changes"
	repltheme "github.com/mochow13/keen-code/internal/cli/repl/theme"
)

const keyCtrlG = "ctrl+g"

func (m *replModel) outputWidth() int {
	if m.changes.SplitVisible() {
		return m.changes.OutputWidth()
	}
	return m.width
}

func (m *replModel) applyOutputWidth() {
	width := m.outputWidth()
	if m.mdRenderer != nil {
		m.mdRenderer.UpdateWidth(width)
	}
	if m.output != nil {
		m.output.SetWidth(width)
	}
	m.viewport.SetWidth(width)
}

// changesHeight lets the split panel extend over the status rows, which
// render in the conversation column only.
func (m *replModel) changesHeight() int {
	if m.changes.FullVisible() {
		return m.viewport.Height()
	}
	return m.viewport.Height() + m.statusRowsHeight()
}

func (m *replModel) afterChangesUpdate() tea.Cmd {
	layoutChanged := m.changes.SetSize(m.width, m.changesHeight())
	m.changes.SetSuspended(m.promptActive())
	agentTurn := m.stream.handler != nil && m.stream.handler.IsActive() &&
		!(m.compaction.active && m.compaction.mode == compactionManual)
	m.changes.SetTurnActive(agentTurn)
	cmd, tickLayoutChanged := m.changes.Tick()
	layoutChanged = layoutChanged || tickLayoutChanged
	cmds := []tea.Cmd{cmd}
	if m.changes.Focused() && !m.changes.Visible() {
		cmds = append(cmds, m.focusInput())
	}
	if layoutChanged && m.width > 0 {
		following := m.viewport.AtBottom()
		m.applyOutputWidth()
		m.updateViewportContent()
		if following {
			m.viewport.GotoBottom()
		}
	}
	return tea.Batch(cmds...)
}

func (m *replModel) promptActive() bool {
	return (m.stream.handler != nil && m.stream.handler.HasPendingPermission()) ||
		m.askUser.Active() || m.modelSelection != nil || m.decision.modelSelection != nil ||
		m.adversary.modelSelection != nil || m.themeSelection != nil ||
		m.sessionPicker != nil || m.usageView != nil || m.taskHint.active
}

func (m *replModel) applyChangesResult(r changes.Result) tea.Cmd {
	cmds := []tea.Cmd{r.Cmd}
	if r.FocusPanel {
		m.blurInput()
	}
	if r.Copy != "" {
		cmds = append(cmds, m.copySelectedTextCmd(r.Copy))
	}
	if r.Notify != "" {
		cmds = append(cmds, m.showNotification(r.Notify))
	}
	if r.Mention != "" {
		value := m.textarea.Value()
		if value != "" && !strings.HasSuffix(value, " ") && !strings.HasSuffix(value, "\n") {
			m.textarea.InsertString(" ")
		}
		m.textarea.InsertString("@" + r.Mention + " ")
		m.adjustTextareaHeight()
	}
	if r.FocusInput {
		cmds = append(cmds, m.focusInput())
	}
	return tea.Batch(cmds...)
}

func (m *replModel) cycleFocus() tea.Cmd {
	switch {
	case m.changes.Focused():
		return m.focusInput()
	case m.textarea.Focused():
		m.blurInput()
		if m.changes.FullVisible() {
			m.changes.Focus()
		}
		return nil
	case m.changes.SplitVisible():
		m.changes.Focus()
		return nil
	default:
		return m.focusInput()
	}
}

func (m *replModel) statusRowsHeight() int {
	return m.spinnerHeight() + m.notificationHeight() + m.todoPanelHeight() + m.queuedHeight()
}

// renderStatusRows renders the spinner or notification, task list and queued
// inputs shown between the conversation and the input box.
func (m *replModel) renderStatusRows() string {
	var b strings.Builder
	width := m.outputWidth()
	if m.loading.showSpinner {
		elapsed := time.Duration(0)
		if !m.loading.startedAt.IsZero() {
			elapsed = time.Since(m.loading.startedAt)
		}
		spinnerText := " " + m.loading.spinner.View() + " " + renderLoadingText(m.loading.text, elapsed)
		if m.notification.text != "" {
			spinnerText += "  " + repltheme.AccentStyle.Render(m.notification.text)
		}
		b.WriteString("\n" + ansi.Truncate(spinnerText, max(width, 1), "…") + "\n")
	} else if m.notification.text != "" {
		b.WriteString("\n  " + ansi.Truncate(repltheme.AccentStyle.Render(m.notification.text), max(1, width-2), "…") + "\n")
	}
	b.WriteString(m.renderTodoPanelView())
	b.WriteString(m.renderQueuedInputs())
	return b.String()
}
