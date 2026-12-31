// Package integration is what Calico's integrations and the Hub that runs them say to each other.
package integration

import (
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// ErrAuthFailed signals a permanent credential/permission failure. When an
// Integration.Run returns an error matching ErrAuthFailed, IntegrationManager
// immediately stops retrying and marks the integration as HealthError until
// the user updates its configuration.
var ErrAuthFailed = errors.New("authentication failed")

type HealthState string

const (
	HealthUnconfigured HealthState = "unconfigured"
	HealthDisabled     HealthState = "disabled"
	HealthConnecting   HealthState = "connecting"
	HealthConnected    HealthState = "connected"
	HealthError        HealthState = "error"
)

// Config passes an integration's persisted config, cursor, and
// in-memory secrets to Run/Test/SamplePull. Secrets is json:"-" so it can
// never be serialized into HTTP API responses or SQLite.
type Config struct {
	Kind    string            `json:"kind"`
	Enabled bool              `json:"enabled"`
	Config  json.RawMessage   `json:"config"`
	Cursor  json.RawMessage   `json:"cursor,omitempty"`
	Secrets map[string]string `json:"-"`
}

// Health is a thread-safe runtime snapshot surfaced in HTTP/SSE.
type Health struct {
	State        HealthState `json:"state"`
	Detail       string      `json:"detail,omitempty"`
	LastError    string      `json:"last_error,omitempty"`
	LastOKAt     *time.Time  `json:"last_ok_at,omitempty"`
	LastActiveAt *time.Time  `json:"last_active_at,omitempty"`
	TodayCount   int         `json:"today_count"`
}

// TestResult is returned by Integration.Test without polluting chat or inbox.
type TestResult struct {
	OK        bool           `json:"ok"`
	Message   string         `json:"message"`
	LatencyMs int64          `json:"latency_ms,omitempty"`
	Detail    map[string]any `json:"detail,omitempty"`
}

// SampleEvent is one read-only preview item returned by PullSampler.
type SampleEvent struct {
	Kind   string    `json:"kind"`
	Repo   string    `json:"repo,omitempty"`
	Tag    string    `json:"tag,omitempty"`
	Title  string    `json:"title"`
	URL    string    `json:"url,omitempty"`
	At     time.Time `json:"at"`
	Action string    `json:"action,omitempty"`
}

// Meta describes an integration for the UI store grid.
type Meta struct {
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Subtitle    string `json:"subtitle"`
	Description string `json:"description"`
	Order       int    `json:"-"`
}

// Event represents an automated event from an external platform (PR/MR,
// CI, issue) routed through durable deduplication and rate limiting.
type Event struct {
	Meta       map[string]string
	Source     string
	DedupKey   string
	Thread     string
	From       string
	Text       string
	Ref        string
	Action     string // optional override: "respond" | "candidate" | "notify"
	Target     string // TargetCalico; empty uses thread subscribers fast path
	NotifyOnly bool   // write inbox + user summary without waking Router
	Summary    string // concise human-facing summary when NotifyOnly is true
	Tone       string // event tone when NotifyOnly is true ("info" | "error")
}

// TargetCalico is the assistant itself, as an Event's Target.
const TargetCalico = "calico"

// CleanAuthError is what to show of a failed sign-in.
func CleanAuthError(err error) string {
	s := strings.TrimSpace(err.Error())
	s = strings.TrimPrefix(s, ErrAuthFailed.Error()+":")
	s = strings.TrimSpace(s)
	if s == "" {
		return "凭据校验失败，请检查配置后重试"
	}
	return s
}

// outboundUnknownError marks an external write whose request may have reached
// the other side with no answer saying whether it landed: a transport error
// or timeout once the request left, a server error, a CLI killed mid-run.
type outboundUnknownError struct{ err error }

func (e *outboundUnknownError) Error() string { return e.err.Error() }
func (e *outboundUnknownError) Unwrap() error { return e.err }

// OutboundUnknown marks err as one that leaves open whether the write went through.
func OutboundUnknown(err error) error {
	if err == nil || IsOutboundUnknown(err) {
		return err
	}
	return &outboundUnknownError{err}
}

func IsOutboundUnknown(err error) bool {
	var u *outboundUnknownError
	return errors.As(err, &u)
}

// MaskID is enough of id to know it by.
func MaskID(id string) string {
	id = strings.TrimSpace(id)
	r := []rune(id)
	if len(r) <= 8 {
		return "***"
	}
	return string(r[:4]) + "…" + string(r[len(r)-3:])
}
