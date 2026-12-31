package gitforge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bibibox/calico/internal/integration"
	"github.com/bibibox/calico/internal/text"
)

const (
	GitHubKind        = "github"
	githubDefaultBase = "https://api.github.com"
	ghTokenTimeout    = 8 * time.Second
)

// GitHubProvider implements Provider and ProviderMeta using GitHub
// REST API with conditional polling (If-Modified-Since / ETag / 304) and
// X-Poll-Interval adherence. It defaults to reusing local `gh auth token`
// (zero credential persistence) and optionally falls back to a read-only PAT
// stored in SecretStore (~/.calico/secrets.json, 0600).
type GitHubProvider struct {
	BaseURL    string
	HTTPClient *http.Client
	GHToken    func(ctx context.Context) (string, error) // what gh is signed in with

	mu        sync.RWMutex
	lastRate  map[string]any
	lastLogin string
}

func NewGitHubProvider(on Computer) *GitHubProvider {
	return &GitHubProvider{
		BaseURL:    githubDefaultBase,
		HTTPClient: &http.Client{Timeout: 15 * time.Second},
		GHToken:    func(ctx context.Context) (string, error) { return defaultGHToken(ctx, on) },
	}
}

func (p *GitHubProvider) Name() string { return GitHubKind }

func (p *GitHubProvider) Meta() integration.Meta {
	return integration.Meta{
		Kind:        GitHubKind,
		Name:        "GitHub",
		Subtitle:    "PR · Issue · CI 主动追踪",
		Description: "零公网增量拉取关注仓库与 @我 的动态，支持只提醒、自动调研出建议，或交给负责该 PR 的 Agent。",
		Order:       20,
	}
}

func (p *GitHubProvider) TermPR() string          { return "PR" }
func (p *GitHubProvider) DefaultAuthMode() string { return "gh" }
func (p *GitHubProvider) DefaultEvents() map[string]bool {
	return map[string]bool{"pr": true, "issue": true, "ci": true}
}

func (p *GitHubProvider) IsConfigured(cfg integration.Config, fc Config) bool {
	if !fc.Configured {
		return false
	}
	if fc.AuthMode == "pat" {
		return strings.TrimSpace(cfg.Secrets["pat"]) != ""
	}
	return true
}

func (p *GitHubProvider) SecretSet(cfg integration.Config) bool {
	return strings.TrimSpace(cfg.Secrets["pat"]) != ""
}

func (p *GitHubProvider) ExtraView(cfg integration.Config) map[string]any {
	out := map[string]any{
		"supports_pat":     true,
		"supports_gh":      true,
		"supports_comment": true,
		"auth_modes":       []string{"gh", "pat"},
	}
	p.mu.RLock()
	if p.lastLogin != "" {
		out["user"] = p.lastLogin
	}
	if len(p.lastRate) > 0 {
		out["rate_limit"] = p.lastRate
	}
	p.mu.RUnlock()
	return out
}

func (p *GitHubProvider) apiBase() string {
	if strings.TrimSpace(p.BaseURL) != "" {
		return strings.TrimRight(p.BaseURL, "/")
	}
	return githubDefaultBase
}

func (p *GitHubProvider) client() *http.Client {
	if p.HTTPClient != nil {
		return p.HTTPClient
	}
	return &http.Client{Timeout: 15 * time.Second}
}

func (p *GitHubProvider) resolveToken(ctx context.Context, cfg Config) (string, error) {
	mode := strings.ToLower(strings.TrimSpace(cfg.AuthMode))
	if mode == "" {
		mode = "gh"
	}
	if mode == "pat" {
		tok := strings.TrimSpace(cfg.Secrets["pat"])
		if tok == "" {
			return "", fmt.Errorf("%w: 请填写只读个人令牌（PAT）或切换为复用本机 gh 登录", integration.ErrAuthFailed)
		}
		return tok, nil
	}
	tok, err := p.GHToken(ctx)
	if err != nil {
		return "", err
	}
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return "", fmt.Errorf("%w: 本机 gh 未返回有效令牌，请先执行 gh auth login 或切换为 PAT", integration.ErrAuthFailed)
	}
	return tok, nil
}

// defaultGHToken invokes GitHub CLI (`gh auth token`) safely. Some hosts carry
// an unrelated binary also named `gh`, so we verify both exit code and a clean
// single-line token shape before accepting the output. Only genuine unauthenticated
// or misconfigured states wrap integration.ErrAuthFailed; timeouts and temporary OS keychain/keyring
// lock errors return plain transient errors so IntegrationManager retries with backoff.
func defaultGHToken(ctx context.Context, on Computer) (string, error) {
	bin, err := exec.LookPath("gh")
	if err != nil {
		return "", fmt.Errorf("%w: 本机未安装 GitHub CLI (gh)，可安装并登录 gh，或切换为个人令牌（PAT）", integration.ErrAuthFailed)
	}
	return execGHToken(ctx, on, bin, ghTokenTimeout)
}

func execGHToken(ctx context.Context, on Computer, bin string, timeout time.Duration) (string, error) {
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if timeout <= 0 {
		timeout = ghTokenTimeout
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, "auth", "token")
	on.Prepare(cmd)
	cmd.WaitDelay = time.Second
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		return "", classifyGHTokenError(ctx.Err(), cctx.Err(), err, errBuf.String(), outBuf.String(), timeout)
	}
	tok := strings.TrimSpace(outBuf.String())
	if tok == "" || strings.ContainsAny(tok, " \t\r\n") || len(tok) < 10 {
		return "", fmt.Errorf("%w: 本机 gh 未返回有效的 GitHub 令牌，请改用个人令牌（PAT）", integration.ErrAuthFailed)
	}
	return tok, nil
}

func classifyGHTokenError(parentCtxErr, cmdCtxErr, runErr error, stderrStr, stdoutStr string, timeout time.Duration) error {
	if parentCtxErr != nil {
		return parentCtxErr
	}
	if errors.Is(cmdCtxErr, context.DeadlineExceeded) || errors.Is(runErr, context.DeadlineExceeded) {
		return fmt.Errorf("获取本机 gh 令牌超时（>%s），稍后自动重试: %w", timeout, context.DeadlineExceeded)
	}
	if errors.Is(runErr, exec.ErrNotFound) {
		return fmt.Errorf("%w: 本机未安装 GitHub CLI (gh)，可安装并登录 gh，或切换为个人令牌（PAT）", integration.ErrAuthFailed)
	}

	combined := strings.TrimSpace(stderrStr + "\n" + stdoutStr)
	low := strings.ToLower(combined)

	if strings.Contains(low, "unknown command") || strings.Contains(low, "unknown flag") || strings.Contains(low, "usage:") {
		return fmt.Errorf("%w: 本机 PATH 中的 gh 不是 GitHub CLI，请切换为个人令牌（PAT）或安装官方 GitHub CLI", integration.ErrAuthFailed)
	}

	// Check transient OS keychain/keyring locks and timeouts BEFORE unauthenticated
	// patterns, because `gh` can emit both a keyring error and a fallback token miss.
	if isTransientGHTokenError(low) {
		if detail := text.Clip(text.OneLine(combined), 120); detail != "" {
			return fmt.Errorf("读取本机 gh 凭据暂时受限（系统钥匙串锁定或超时），稍后自动重试：%s", detail)
		}
		return errors.New("读取本机 gh 凭据暂时受限（系统钥匙串锁定或超时），稍后自动重试")
	}

	if isUnauthenticatedGHTokenError(low) {
		return fmt.Errorf("%w: 本机 gh 尚未登录 GitHub，请先运行 gh auth login 或切换为个人令牌（PAT）", integration.ErrAuthFailed)
	}

	// Unexpected non-auth CLI failure (e.g., OS signal kill or transient I/O):
	// keep it transient so IntegrationManager retries with exponential backoff.
	if detail := text.Clip(text.OneLine(combined), 120); detail != "" {
		return fmt.Errorf("调用本机 gh auth token 失败，稍后自动重试：%s", detail)
	}
	return fmt.Errorf("调用本机 gh auth token 失败，稍后自动重试：%v", runErr)
}

func isTransientGHTokenError(low string) bool {
	for _, kw := range []string{
		"user interaction is not allowed",
		"interaction is not allowed",
		"errsecinteractionnotallowed",
		"-25308",
		"keychain is locked",
		"keychain locked",
		"locked keychain",
		"keychain cannot be accessed",
		"cannot access keychain",
		"errsecauthfailed",
		"-25293",
		"failed to unlock",
		"keyring is locked",
		"keyring locked",
		"collection is locked",
		"object is locked",
		"cannot autolaunch d-bus",
		"timed out",
		"timeout",
		"deadline exceeded",
		"temporarily unavailable",
		"resource busy",
	} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	if strings.Contains(low, "keychain") || strings.Contains(low, "secret service") {
		for _, sub := range []string{"locked", "unavailable", "not allowed", "busy", "denied", "cannot be opened"} {
			if strings.Contains(low, sub) {
				return true
			}
		}
	}
	return false
}

func isUnauthenticatedGHTokenError(low string) bool {
	for _, kw := range []string{
		"no oauth token",
		"no token found",
		"not logged in",
		"gh auth login",
		"not authenticated",
		"authentication required",
		"no hosts",
		"no default host",
		"could not be found in the keychain",
		"secret not found in keyring",
	} {
		if strings.Contains(low, kw) {
			return true
		}
	}
	return false
}

type ghHTTPResp struct {
	Status       int
	Body         []byte
	ETag         string
	LastModified string
	PollInterval time.Duration
	RateLimit    map[string]any
}

func (p *GitHubProvider) doGET(ctx context.Context, tok, path, etag, lastMod string) (ghHTTPResp, error) {
	url := p.apiBase() + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return ghHTTPResp{}, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "calico-gitforge")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	if lastMod != "" {
		req.Header.Set("If-Modified-Since", lastMod)
	}

	resp, err := p.client().Do(req)
	if err != nil {
		return ghHTTPResp{}, err
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	out := ghHTTPResp{
		Status:       resp.StatusCode,
		Body:         body,
		ETag:         strings.TrimSpace(resp.Header.Get("ETag")),
		LastModified: strings.TrimSpace(resp.Header.Get("Last-Modified")),
	}
	if sec, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("X-Poll-Interval"))); err == nil && sec > 0 {
		out.PollInterval = time.Duration(sec) * time.Second
	}
	if rem := strings.TrimSpace(resp.Header.Get("X-RateLimit-Remaining")); rem != "" {
		rl := map[string]any{"remaining": rem}
		if n, err := strconv.Atoi(rem); err == nil {
			rl["remaining"] = n
		}
		if lim := strings.TrimSpace(resp.Header.Get("X-RateLimit-Limit")); lim != "" {
			if n, err := strconv.Atoi(lim); err == nil {
				rl["limit"] = n
			} else {
				rl["limit"] = lim
			}
		}
		out.RateLimit = rl
		p.mu.Lock()
		p.lastRate = rl
		p.mu.Unlock()
	}

	if resp.StatusCode == http.StatusUnauthorized {
		return out, fmt.Errorf("%w: GitHub 凭据无效或已过期（HTTP 401），请更新 PAT 或重新登录 gh", integration.ErrAuthFailed)
	}
	if resp.StatusCode == http.StatusForbidden {
		lower := strings.ToLower(string(body))
		if strings.Contains(lower, "rate limit") {
			return out, errors.New("GitHub API 触发频率限制，稍后自动重试")
		}
		if strings.Contains(lower, "bad credentials") || strings.Contains(lower, "token") || strings.Contains(lower, "resource not accessible") {
			return out, fmt.Errorf("%w: GitHub 令牌权限不足或已失效（HTTP 403）", integration.ErrAuthFailed)
		}
		return out, fmt.Errorf("GitHub API 返回 HTTP 403")
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return out, errors.New("GitHub API 请求过多（HTTP 429），稍后自动重试")
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotModified {
		return out, fmt.Errorf("GitHub API 返回 HTTP %d", resp.StatusCode)
	}
	return out, nil
}

func (p *GitHubProvider) doPOSTJSON(ctx context.Context, tok, path string, payload any) (ghHTTPResp, error) {
	rawBody, err := json.Marshal(payload)
	if err != nil {
		return ghHTTPResp{}, err
	}
	url := p.apiBase() + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(rawBody))
	if err != nil {
		return ghHTTPResp{}, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "calico-gitforge")
	req.Header.Set("Content-Type", "application/json")

	resp, err := p.client().Do(req)
	if err != nil {
		var opErr *net.OpError
		if errors.As(err, &opErr) && opErr.Op == "dial" {
			return ghHTTPResp{}, err // never connected: nothing was posted
		}
		return ghHTTPResp{}, integration.OutboundUnknown(err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	out := ghHTTPResp{
		Status: resp.StatusCode,
		Body:   body,
	}
	if resp.StatusCode >= 500 {
		return out, integration.OutboundUnknown(fmt.Errorf("GitHub 发表评论失败（HTTP %d），评论可能已发出", resp.StatusCode))
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return out, fmt.Errorf("%w: GitHub 凭据无效或已过期（HTTP 401），请更新 PAT 或重新登录 gh", integration.ErrAuthFailed)
	}
	if resp.StatusCode == http.StatusForbidden {
		lower := strings.ToLower(string(body))
		if strings.Contains(lower, "rate limit") {
			return out, errors.New("GitHub API 触发频率限制，请稍后重试")
		}
		return out, errors.New("GitHub 令牌缺少评论写入权限（HTTP 403），请使用具备写入权限的 gh 登录态或更新 PAT")
	}
	if resp.StatusCode == http.StatusNotFound {
		return out, errors.New("目标仓库或 PR/Issue 不存在，或当前令牌无访问权限（HTTP 404）")
	}
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return out, fmt.Errorf("GitHub 发表评论失败（HTTP %d）", resp.StatusCode)
	}
	return out, nil
}

// PostComment implements Commenter by posting a human-confirmed comment
// to a GitHub Pull Request or Issue via POST /repos/{owner}/{repo}/issues/{n}/comments.
func (p *GitHubProvider) PostComment(ctx context.Context, cfg Config, target CommentTarget, body string) (CommentResult, error) {
	repo := NormalizeRepo(target.Repo)
	if repo == "" || !cliRepoRe.MatchString(repo) {
		return CommentResult{}, errors.New("无效的仓库名称（需形如 owner/repo）")
	}
	if target.Number <= 0 {
		return CommentResult{}, errors.New("缺少有效的 PR/Issue 编号")
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return CommentResult{}, errors.New("评论内容不能为空")
	}
	tok, err := p.resolveToken(ctx, cfg)
	if err != nil {
		return CommentResult{}, err
	}
	path := fmt.Sprintf("/repos/%s/issues/%d/comments", repo, target.Number)
	res, err := p.doPOSTJSON(ctx, tok, path, map[string]string{"body": body})
	if err != nil {
		return CommentResult{}, err
	}
	var parsed struct {
		ID      int64  `json:"id"`
		HTMLURL string `json:"html_url"`
	}
	_ = json.Unmarshal(res.Body, &parsed)
	cid := ""
	if parsed.ID > 0 {
		cid = strconv.FormatInt(parsed.ID, 10)
	}
	return CommentResult{
		Provider:  GitHubKind,
		Repo:      repo,
		Number:    target.Number,
		CommentID: cid,
		URL:       strings.TrimSpace(parsed.HTMLURL),
	}, nil
}

func (p *GitHubProvider) Probe(ctx context.Context, cfg Config) (Identity, error) {
	tok, err := p.resolveToken(ctx, cfg)
	if err != nil {
		return Identity{}, err
	}
	res, err := p.doGET(ctx, tok, "/user", "", "")
	if err != nil {
		return Identity{}, err
	}
	var u struct {
		Login string `json:"login"`
	}
	if err := json.Unmarshal(res.Body, &u); err != nil || strings.TrimSpace(u.Login) == "" {
		return Identity{}, fmt.Errorf("%w: 无法识别 GitHub 登录身份", integration.ErrAuthFailed)
	}
	login := strings.TrimSpace(u.Login)
	p.mu.Lock()
	p.lastLogin = login
	p.mu.Unlock()

	var repos []string
	if rres, rerr := p.doGET(ctx, tok, "/user/repos?sort=pushed&per_page=8", "", ""); rerr == nil && rres.Status == http.StatusOK {
		var list []struct {
			FullName string `json:"full_name"`
		}
		if json.Unmarshal(rres.Body, &list) == nil {
			for _, r := range list {
				if nr := NormalizeRepo(r.FullName); nr != "" {
					repos = append(repos, nr)
				}
			}
		}
	}
	return Identity{
		User:      login,
		Repos:     repos,
		RateLimit: res.RateLimit,
		Detail:    "304 条件请求就绪",
	}, nil
}

func (p *GitHubProvider) Poll(ctx context.Context, cfg Config, cursor Cursor) ([]Item, Cursor, time.Duration, error) {
	tok, err := p.resolveToken(ctx, cfg)
	if err != nil {
		return nil, cursor, 0, err
	}
	next := cursor
	if next.RepoETags == nil {
		next.RepoETags = map[string]string{}
	}
	if next.RepoLastMod == nil {
		next.RepoLastMod = map[string]string{}
	}

	var items []Item
	var pollInterval time.Duration

	// 1. Participating notifications (@mention, review_requested, assign, etc.).
	if cfg.WatchMentions {
		lastMod := next.LastModified
		if lastMod == "" && !next.Watermark.IsZero() {
			lastMod = next.Watermark.UTC().Format(http.TimeFormat)
		}
		res, err := p.doGET(ctx, tok, "/notifications?participating=true&per_page=30", next.ETag, lastMod)
		if err != nil {
			return nil, cursor, 0, err
		}
		if res.PollInterval > pollInterval {
			pollInterval = res.PollInterval
		}
		if res.ETag != "" {
			next.ETag = res.ETag
		}
		if res.LastModified != "" {
			next.LastModified = res.LastModified
		}
		if res.Status == http.StatusOK {
			items = append(items, parseGitHubNotifications(res.Body)...)
		}
	}

	// 2. Watched repository events & failed Actions runs.
	wantEvents := eventEnabled(cfg.Events, "pr") || eventEnabled(cfg.Events, "issue")
	wantCI := eventEnabled(cfg.Events, "ci")
	for _, repo := range cfg.Repos {
		repo = NormalizeRepo(repo)
		if repo == "" {
			continue
		}
		if wantEvents {
			etag := next.RepoETags["evt:"+repo]
			res, err := p.doGET(ctx, tok, "/repos/"+repo+"/events?per_page=20", etag, "")
			if err != nil {
				if errors.Is(err, integration.ErrAuthFailed) {
					return nil, cursor, 0, err
				}
				continue
			}
			if res.PollInterval > pollInterval {
				pollInterval = res.PollInterval
			}
			if res.ETag != "" {
				next.RepoETags["evt:"+repo] = res.ETag
			}
			if res.Status == http.StatusOK {
				items = append(items, parseGitHubRepoEvents(repo, res.Body)...)
			}
		}
		if wantCI {
			etag := next.RepoETags["ci:"+repo]
			res, err := p.doGET(ctx, tok, "/repos/"+repo+"/actions/runs?status=completed&per_page=10", etag, "")
			if err != nil {
				if errors.Is(err, integration.ErrAuthFailed) {
					return nil, cursor, 0, err
				}
				continue
			}
			if res.ETag != "" {
				next.RepoETags["ci:"+repo] = res.ETag
			}
			if res.Status == http.StatusOK {
				items = append(items, parseGitHubActionRuns(repo, res.Body)...)
			}
		}
	}

	return items, next, pollInterval, nil
}

func (p *GitHubProvider) Sample(ctx context.Context, cfg Config, limit int) ([]Item, error) {
	tok, err := p.resolveToken(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 9
	}
	var items []Item

	if cfg.WatchMentions {
		if res, err := p.doGET(ctx, tok, "/notifications?participating=true&all=true&per_page=12", "", ""); err == nil && res.Status == http.StatusOK {
			items = append(items, parseGitHubNotifications(res.Body)...)
		} else if errors.Is(err, integration.ErrAuthFailed) {
			return nil, err
		}
	}

	wantEvents := eventEnabled(cfg.Events, "pr") || eventEnabled(cfg.Events, "issue")
	wantCI := eventEnabled(cfg.Events, "ci")
	for _, repo := range cfg.Repos {
		repo = NormalizeRepo(repo)
		if repo == "" {
			continue
		}
		if wantEvents {
			if res, err := p.doGET(ctx, tok, "/repos/"+repo+"/events?per_page=10", "", ""); err == nil && res.Status == http.StatusOK {
				items = append(items, parseGitHubRepoEvents(repo, res.Body)...)
			} else if errors.Is(err, integration.ErrAuthFailed) {
				return nil, err
			}
		}
		if wantCI {
			if res, err := p.doGET(ctx, tok, "/repos/"+repo+"/actions/runs?status=completed&per_page=8", "", ""); err == nil && res.Status == http.StatusOK {
				items = append(items, parseGitHubActionRuns(repo, res.Body)...)
			} else if errors.Is(err, integration.ErrAuthFailed) {
				return nil, err
			}
		}
	}
	return items, nil
}

// ---------------------------------------------------------------- GitHub JSON parsers

func parseGitHubNotifications(raw []byte) []Item {
	var list []struct {
		ID         string `json:"id"`
		Reason     string `json:"reason"`
		UpdatedAt  string `json:"updated_at"`
		Repository struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
		Subject struct {
			Title string `json:"title"`
			URL   string `json:"url"`
			Type  string `json:"type"`
		} `json:"subject"`
	}
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	out := make([]Item, 0, len(list))
	for _, n := range list {
		repo := NormalizeRepo(n.Repository.FullName)
		if repo == "" {
			continue
		}
		at, _ := time.Parse(time.RFC3339, n.UpdatedAt)
		num := trailingNumber(n.Subject.URL)
		kind := "issue"
		webSeg := "issues"
		switch n.Subject.Type {
		case "PullRequest":
			kind = "pr"
			webSeg = "pull"
		case "CheckSuite":
			kind = "ci"
		case "Issue":
			kind = "issue"
		default:
			kind = "mention"
		}
		webURL := "https://github.com/" + repo
		if num > 0 && kind != "ci" {
			webURL = fmt.Sprintf("https://github.com/%s/%s/%d", repo, webSeg, num)
		}
		tag := ghReasonTag(n.Reason, kind)
		out = append(out, Item{
			DedupKey: fmt.Sprintf("gh:notif:%s:%s", n.ID, n.UpdatedAt),
			Kind:     kind,
			Repo:     repo,
			Number:   num,
			Tag:      tag,
			Title:    strings.TrimSpace(n.Subject.Title),
			URL:      webURL,
			At:       at,
		})
	}
	return out
}

func ghReasonTag(reason, kind string) string {
	switch reason {
	case "review_requested":
		return "PR 评审"
	case "mention", "team_mention":
		return "评论 @我"
	case "assign":
		return "指派给我"
	case "ci_activity":
		return "CI 动态"
	case "comment":
		if kind == "pr" {
			return "PR 新评论"
		}
		return "Issue 新评论"
	default:
		return defaultItemTag(kind, "PR")
	}
}

func parseGitHubRepoEvents(repo string, raw []byte) []Item {
	var list []struct {
		ID        string `json:"id"`
		Type      string `json:"type"`
		CreatedAt string `json:"created_at"`
		Actor     struct {
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"actor"`
		Payload map[string]any `json:"payload"`
	}
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	out := make([]Item, 0, len(list))
	for _, ev := range list {
		at, _ := time.Parse(time.RFC3339, ev.CreatedAt)
		author := strings.TrimSpace(ev.Actor.Login)
		isBot := strings.EqualFold(ev.Actor.Type, "Bot")
		p := ev.Payload
		action := anyString(p["action"])

		switch ev.Type {
		case "PullRequestEvent":
			num, _ := strconv.Atoi(anyString(jsonPath(p, "pull_request.number")))
			if num == 0 {
				num, _ = strconv.Atoi(anyString(p["number"]))
			}
			title := anyString(jsonPath(p, "pull_request.title"))
			url := anyString(jsonPath(p, "pull_request.html_url"))
			body := anyString(jsonPath(p, "pull_request.body"))
			tag := "PR " + action
			if action == "opened" {
				tag = "新建 PR"
			} else if action == "review_requested" {
				tag = "PR 评审"
			}
			out = append(out, Item{
				DedupKey:  "gh:evt:" + ev.ID,
				Kind:      "pr",
				Repo:      repo,
				Number:    num,
				Tag:       tag,
				Title:     title,
				Body:      body,
				Author:    author,
				AuthorBot: isBot,
				URL:       url,
				At:        at,
			})
		case "PullRequestReviewEvent", "PullRequestReviewCommentEvent":
			num, _ := strconv.Atoi(anyString(jsonPath(p, "pull_request.number")))
			title := anyString(jsonPath(p, "pull_request.title"))
			body := anyString(jsonPath(p, "comment.body"))
			if body == "" {
				body = anyString(jsonPath(p, "review.body"))
			}
			url := anyString(jsonPath(p, "comment.html_url"))
			if url == "" {
				url = anyString(jsonPath(p, "review.html_url"))
			}
			if url == "" {
				url = anyString(jsonPath(p, "pull_request.html_url"))
			}
			out = append(out, Item{
				DedupKey:  "gh:evt:" + ev.ID,
				Kind:      "pr",
				Repo:      repo,
				Number:    num,
				Tag:       "PR 评审评论",
				Title:     title,
				Body:      body,
				Author:    author,
				AuthorBot: isBot,
				URL:       url,
				At:        at,
			})
		case "IssueCommentEvent", "IssuesEvent":
			num, _ := strconv.Atoi(anyString(jsonPath(p, "issue.number")))
			title := anyString(jsonPath(p, "issue.title"))
			body := anyString(jsonPath(p, "comment.body"))
			if body == "" {
				body = anyString(jsonPath(p, "issue.body"))
			}
			url := anyString(jsonPath(p, "comment.html_url"))
			if url == "" {
				url = anyString(jsonPath(p, "issue.html_url"))
			}
			kind := "issue"
			tag := "Issue 新评论"
			if jsonPath(p, "issue.pull_request") != nil {
				kind = "pr"
				tag = "PR 新评论"
			} else if ev.Type == "IssuesEvent" {
				tag = "Issue " + action
			}
			out = append(out, Item{
				DedupKey:  "gh:evt:" + ev.ID,
				Kind:      kind,
				Repo:      repo,
				Number:    num,
				Tag:       tag,
				Title:     title,
				Body:      body,
				Author:    author,
				AuthorBot: isBot,
				URL:       url,
				At:        at,
			})
		}
	}
	return out
}

func parseGitHubActionRuns(repo string, raw []byte) []Item {
	var resp struct {
		Runs []struct {
			ID           int64  `json:"id"`
			RunAttempt   int    `json:"run_attempt"`
			Name         string `json:"name"`
			HeadBranch   string `json:"head_branch"`
			Conclusion   string `json:"conclusion"`
			HTMLURL      string `json:"html_url"`
			UpdatedAt    string `json:"updated_at"`
			PullRequests []struct {
				Number int `json:"number"`
			} `json:"pull_requests"`
		} `json:"workflow_runs"`
	}
	if json.Unmarshal(raw, &resp) != nil {
		return nil
	}
	out := make([]Item, 0, len(resp.Runs))
	for _, r := range resp.Runs {
		concl := strings.TrimSpace(r.Conclusion)
		if concl == "" {
			continue
		}
		at, _ := time.Parse(time.RFC3339, r.UpdatedAt)
		num := 0
		if len(r.PullRequests) > 0 {
			num = r.PullRequests[0].Number
		}
		attempt := r.RunAttempt
		if attempt <= 0 {
			attempt = 1
		}
		title := strings.TrimSpace(r.Name)
		if r.HeadBranch != "" {
			title = fmt.Sprintf("%s (%s) · %s", title, r.HeadBranch, concl)
		}
		out = append(out, Item{
			DedupKey:   fmt.Sprintf("gh:run:%d:%d:%s", r.ID, attempt, concl),
			Kind:       "ci",
			Repo:       repo,
			Number:     num,
			Tag:        "CI 失败",
			Title:      title,
			Conclusion: concl,
			URL:        strings.TrimSpace(r.HTMLURL),
			At:         at,
		})
	}
	return out
}

func trailingNumber(u string) int {
	u = strings.TrimRight(strings.TrimSpace(u), "/")
	idx := strings.LastIndexByte(u, '/')
	if idx < 0 || idx == len(u)-1 {
		return 0
	}
	n, _ := strconv.Atoi(u[idx+1:])
	return n
}
