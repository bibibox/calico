package calico

import (
	"encoding/json"
	"regexp"
)

// The Hub decides what each chat:main row is, whether the main timeline shows
// it and whether it counts as unread. Read progress lives in chat_read.go.

// Entry.Kind values, stamped where the event is produced. These known kinds
// mark rows the main timeline leaves out; any other kind stays visible.
const (
	entryKindWorkerNoise  = "worker_noise"  // turn done, waiting, stopped, exited, back; older error and sleep rows
	entryKindWorkerReport = "worker_report" // folded into the Calico reply that answers it
	entryKindMaint        = "maint"         // Calico's own housekeeping: dreaming, session handover, watchdog nudges
	entryKindReminder     = "reminder"      // a reminder the human set, posted when due without Calico
)

// skipsAutoContext is the one rule, by entry or timer kind, for what context
// Calico assembles on its own leaves out: reminders are for the human alone.
// Dream input, memory, active topics, routine signals and the task index skip
// them; what the human views or asks for still has them.
func skipsAutoContext(kind string) bool {
	return kind == entryKindReminder || kind == timerKindReminder
}

// Rows stored before Kind existed are classified by their wording.
var (
	legacyWorkerReportRe = regexp.MustCompile(`(?i)\s(?:回报[：:]|reported:)`)
	legacyWorkerNoiseRe  = regexp.MustCompile(`\s(完成了一轮|等你确认|已停止|已退出|回来了（herdr 恢复了它的窗格）)$`)
	legacyWorkerSleepRe  = regexp.MustCompile(`^已自动休眠\s+\S+`)
	legacyWorkerErrorRe  = regexp.MustCompile(`\s(?:出错了(?:（已自动重试\s*\d+\s*次）)?[：:]|的\s+\S+\s+没有跑起来（或已退出），任务没发出去)`)
	legacyMaintRe        = regexp.MustCompile(`(?i)^(?:Calico\s+(?:睡一会儿|醒了|的上下文|换了一个新会话|卡住了\s+\d+\s+分钟|新模型配置已保存)|Hub\s+重启后已自动清理上次未完成的整理记忆工作区|Calico\s+(?:switched to a new session|is handing over|is dreaming|woke up|context))`)
)

func entryKind(e *Entry) string {
	if e.Kind != "" || e.Role != "event" {
		return e.Kind
	}
	if e.Ref != "" && e.Ref != routerName && !isPeerEventRef(e.Ref) {
		switch {
		case e.Tone != "spawn" && e.Tone != "error" && e.Tone != "blocked" && legacyWorkerReportRe.MatchString(e.Text):
			return entryKindWorkerReport
		case (e.Tone == "done" || e.Tone == "info" || e.Tone == "blocked") && legacyWorkerNoiseRe.MatchString(e.Text),
			e.Tone == "info" && legacyWorkerSleepRe.MatchString(e.Text),
			e.Tone == "error" && legacyWorkerErrorRe.MatchString(e.Text):
			return entryKindWorkerNoise
		}
	}
	if e.Tone == "info" && !isPeerEventRef(e.Ref) && legacyMaintRe.MatchString(e.Text) {
		return entryKindMaint
	}
	return ""
}

// mainEntryView is the single reading of a chat:main row shared by the
// timeline JSON, search, quotes and read progress. The fields beside the entry
// are derived on each call and never stored; the entry is left as it is.
type mainEntryView struct {
	*Entry
	Kind           string `json:"kind,omitempty"`   // event rows only
	Hidden         bool   `json:"hidden,omitempty"` // left out of the main timeline
	CountsAsUnread bool   `json:"counts_as_unread"` // Calico replies, and visible error, blocked or reminder rows
}

// classifyMain reads e; a nil entry is neither hidden nor unread.
func classifyMain(e *Entry) mainEntryView {
	v := mainEntryView{Entry: e}
	if e == nil {
		return v
	}
	switch e.Role {
	case "user":
		// In-place replies settle under the message they answer.
		v.Hidden = e.InPlace && e.Re != nil && e.Re.Entry != ""
	case "calico":
		v.CountsAsUnread = e.ID != ""
	case "event":
		v.Kind = entryKind(e)
		switch v.Kind {
		case entryKindWorkerNoise, entryKindWorkerReport, entryKindMaint:
			v.Hidden = true
		default:
			v.Hidden = e.Ref == routerName && e.Tone == "info" // the router's own status lines
		}
		// A visible error, blocked or reminder row needs the human like a reply does.
		v.CountsAsUnread = !v.Hidden && e.ID != "" && (e.Tone == "error" || e.Tone == "blocked" || v.Kind == entryKindReminder)
	}
	return v
}

func hiddenOnMainTimeline(e *Entry) bool { return classifyMain(e).Hidden }

func countsAsUnread(e *Entry) bool { return classifyMain(e).CountsAsUnread }

// mainEntries sends entries with the Hub's classification, skipping nil ones.
type mainEntries []*Entry

func (es mainEntries) MarshalJSON() ([]byte, error) {
	out := make([]mainEntryView, 0, len(es))
	for _, e := range es {
		if e != nil {
			out = append(out, classifyMain(e))
		}
	}
	return json.Marshal(out)
}
