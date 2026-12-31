// Package gitforge follows code hosts for Calico: GitHub, and any other through a command-line tool of this computer
// (CLIProvider). It polls, leaves out the noise, and hands on what is new.
package gitforge

import (
	"context"
	"time"
)

// Provider defines the Phase 2 pluggable code-hosting data source contract.
type Provider interface {
	Name() string
	Probe(ctx context.Context, cfg Config) (Identity, error)
	Poll(ctx context.Context, cfg Config, cursor Cursor) ([]Item, Cursor, time.Duration, error)
	Sample(ctx context.Context, cfg Config, limit int) ([]Item, error)
}

// CommentTarget identifies a PR/MR or Issue on a GitForge provider for a
// human-confirmed comment.
type CommentTarget struct {
	Repo   string `json:"repo"`
	Number int    `json:"number"`
	Kind   string `json:"kind,omitempty"` // optional: "pr" | "mr" | "issue"
}

// CommentResult describes a posted comment returned by Commenter.
type CommentResult struct {
	Provider  string `json:"provider"`
	Repo      string `json:"repo"`
	Number    int    `json:"number"`
	CommentID string `json:"comment_id,omitempty"`
	URL       string `json:"url,omitempty"`
}

// Commenter is optionally implemented by Provider implementations
// that support posting a human-confirmed comment back to a PR/MR or Issue.
type Commenter interface {
	PostComment(ctx context.Context, cfg Config, target CommentTarget, body string) (CommentResult, error)
}

type Config struct {
	Repos         []string          `json:"repos,omitempty"`
	WatchMentions bool              `json:"watch_mentions"`
	Events        map[string]bool   `json:"events,omitempty"`
	HandleMode    string            `json:"handle_mode,omitempty"`
	AuthMode      string            `json:"auth_mode,omitempty"`
	PollInterval  int               `json:"poll_interval,omitempty"`
	IgnoreBots    *bool             `json:"ignore_bots,omitempty"`
	Configured    bool              `json:"configured,omitempty"`
	Secrets       map[string]string `json:"-"`
}

type Identity struct {
	User      string         `json:"user,omitempty"`
	Repos     []string       `json:"repos,omitempty"`
	RateLimit map[string]any `json:"rate_limit,omitempty"`
	Detail    string         `json:"detail,omitempty"`
}

type Cursor struct {
	ETag         string            `json:"etag,omitempty"`
	LastModified string            `json:"last_modified,omitempty"`
	Watermark    time.Time         `json:"watermark,omitempty"`
	RepoETags    map[string]string `json:"repo_etags,omitempty"`
	RepoLastMod  map[string]string `json:"repo_last_mod,omitempty"`
	Initialized  bool              `json:"initialized,omitempty"`
}

type Item struct {
	DedupKey   string    `json:"dedup_key"`
	Kind       string    `json:"kind"`
	Repo       string    `json:"repo"`
	Number     int       `json:"number,omitempty"`
	Tag        string    `json:"tag,omitempty"`
	Title      string    `json:"title"`
	Body       string    `json:"body,omitempty"`
	Author     string    `json:"author,omitempty"`
	AuthorBot  bool      `json:"author_bot,omitempty"`
	Conclusion string    `json:"conclusion,omitempty"`
	URL        string    `json:"url,omitempty"`
	At         time.Time `json:"at"`
}
