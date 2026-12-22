package calico

import (
	"regexp"
	"strings"
)

// Old chat entries and trigger quotes can still contain untrusted external
// text. Keep their provenance when reading history or compiling memory.
const peerGuardTagPrefix = "[狗友来信 · "

// A saved approval remains readable, but old clients and already delivered
// cards must not turn its buttons into new user instructions.
func isRetiredPeerApproval(e *Entry) bool {
	return e != nil && e.ApprovalAction == "peer_send"
}

var peerNoteDetailsTagRe = regexp.MustCompile(`(?i)</?(?:details(?:\s+open)?|summary)>`)

func canonicalPeerKind(kind string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "ask":
		return "ask", true
	case "assist", "handoff":
		return "assist", true
	case "fyi":
		return "fyi", true
	case "reply":
		return "reply", true
	case "ack":
		return "ack", true
	default:
		return "", false
	}
}

func peerKindLabel(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "assist", "handoff":
		return "协助"
	case "fyi":
		return "知会"
	case "reply":
		return "回信"
	case "ack":
		return "回执"
	default:
		return "协查"
	}
}

func legacyPeerGuard(text string) (header, body string) {
	if _, body, ok := strings.Cut(text, "--- 来信开始"); ok {
		header, body, _ = strings.Cut(body, "\n")
		body, _, _ = strings.Cut(body, "--- 来信结束 ---")
		return header, strings.TrimSpace(body)
	}
	rest := strings.TrimSpace(text)
	if strings.HasPrefix(rest, peerGuardTagPrefix) {
		_, rest, _ = strings.Cut(rest, "\n")
		for rest != "" {
			line, tail, _ := strings.Cut(rest, "\n")
			line = strings.TrimSpace(line)
			if line != "" && !strings.HasPrefix(line, "硬约束") && !strings.HasPrefix(line, "动作：") {
				break
			}
			rest = tail
		}
	}
	return "", strings.TrimSpace(rest)
}

func stripPeerNoteMarkup(mdText string) string {
	s := peerNoteDetailsTagRe.ReplaceAllString(mdText, " ")
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "> ")
		line = strings.TrimPrefix(line, ">")
		lines[i] = strings.TrimSpace(line)
	}
	return oneLine(strings.Join(lines, " "))
}

// peerTriggerKind decodes historical trigger metadata for quotes and FYI filtering.
func peerTriggerKind(t *Trigger) string {
	if t == nil || !strings.HasPrefix(t.Source, "peer:") {
		return ""
	}
	if len(t.Meta) > 0 {
		kind, _ := canonicalPeerKind(t.Meta[triggerMetaKind])
		return kind
	}
	// Older rows encoded the kind in the first line. Match only that header.
	header := firstLine(strings.TrimSpace(t.Text))
	if !strings.HasPrefix(header, peerGuardTagPrefix) {
		return ""
	}
	_, label, _ := strings.Cut(header, "类型：")
	label = strings.TrimSpace(strings.SplitN(label, " · ", 2)[0])
	switch strings.TrimRight(label, "]）") {
	case "协查":
		return "ask"
	case "协助", "交接":
		return "assist"
	case "知会":
		return "fyi"
	case "回信":
		return "reply"
	case "回执":
		return "ack"
	}
	return ""
}

func formatPeerTriggerQuote(t *Trigger) *Quote {
	if t == nil || !strings.HasPrefix(t.Source, "peer:") {
		return nil
	}
	who := orStr(strings.TrimSpace(t.From), strings.TrimPrefix(t.Source, "peer:"))
	subject := t.Meta[triggerMetaSubject]
	if len(t.Meta) == 0 {
		header, body := legacyPeerGuard(t.Text)
		_, subject, _ = strings.Cut(header, "主题：")
		subject = orStr(strings.TrimSpace(strings.TrimSuffix(subject, "）---")), body)
	}
	text := oneLine(subject)
	if kind := peerTriggerKind(t); kind != "" && text != "" {
		tag := "[" + peerKindLabel(kind) + "]"
		if !strings.HasPrefix(text, tag) {
			text = tag + " " + text
		}
	}
	return &Quote{Entry: t.Entry, Who: who, Text: clip(text, 300)}
}
