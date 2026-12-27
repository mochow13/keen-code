package agentcore

func DropRetainedToolOutput(messages []Message) bool {
	changed := false
	for i := range messages {
		memory := messages[i].TurnMemory
		if memory == nil {
			continue
		}
		for j := range memory.ToolActivity {
			if dropRetainedActivityOutput(&memory.ToolActivity[j]) {
				changed = true
			}
		}
	}
	return changed
}

func dropRetainedActivityOutput(activity *HistoricalToolActivity) bool {
	changed := activity.HasRawOutput || activity.RawOutput != nil || activity.CallID != "" || activity.Replay != nil
	if activity.Tool != ToolNameAskUser && activity.RetainedOutput != nil {
		activity.RetainedOutput = nil
		changed = true
	}
	activity.HasRawOutput = false
	activity.RawOutput = nil
	activity.CallID = ""
	activity.Replay = nil
	return changed
}
