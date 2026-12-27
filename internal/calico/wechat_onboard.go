package calico

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"
)

const (
	wechatOnboardTTL            = 5 * time.Minute
	wechatOnboardPollInterval   = 2 * time.Second
	wechatOnboardQRSize         = 320
	wechatOnboardStateIdle      = "idle"
	wechatOnboardStateWaiting   = "waiting"
	wechatOnboardStateScanned   = "scanned"
	wechatOnboardStateCompleted = "completed"
	wechatOnboardStateExpired   = "expired"
	wechatOnboardStateError     = "error"
)

// WeChatOnboardView is the QR login as the web page sees it: never with the
// bot_token or the QR code's ticket.
type WeChatOnboardView struct {
	State        string `json:"state"`
	QRDataURL    string `json:"qr_data_url,omitempty"`
	RemainingSec int    `json:"remaining_sec,omitempty"`
	Error        string `json:"error,omitempty"`
}

type ilinkGetQRCodeResp struct {
	QRCode           string `json:"qrcode"`
	QRCodeImgContent string `json:"qrcode_img_content"`
	Ret              int    `json:"ret"`
	ErrCode          int    `json:"errcode"`
	ErrMsg           string `json:"errmsg"`
}

type ilinkQRCodeStatusResp struct {
	Status      string `json:"status"` // "wait" | "scaned" | "scanned" | "confirmed" | "expired"
	BotToken    string `json:"bot_token"`
	ILinkBotID  string `json:"ilink_bot_id"`
	ILinkUserID string `json:"ilink_user_id"`
	BaseURL     string `json:"baseurl"`
}

type wechatOnboardSession struct {
	state     string
	baseURL   string
	qrTicket  string
	qrDataURL string
	expiresAt time.Time
	errMsg    string
	cancel    context.CancelFunc
}

func (s *wechatOnboardSession) view() WeChatOnboardView {
	if s == nil {
		return WeChatOnboardView{State: wechatOnboardStateIdle}
	}
	v := WeChatOnboardView{State: s.state, Error: s.errMsg}
	if s.state == wechatOnboardStateWaiting || s.state == wechatOnboardStateScanned {
		v.QRDataURL = s.qrDataURL
		v.RemainingSec = max(0, int(time.Until(s.expiresAt).Seconds()))
	}
	return v
}

// wechatOnboarder runs the QR login that binds a personal WeChat ClawBot, one
// code at a time.
type wechatOnboarder struct {
	wx *WeChatAdapter

	mu      sync.Mutex // also held while a confirmed code is saved, so a cancel cannot slip in between
	session *wechatOnboardSession

	// Test seams.
	pollInterval time.Duration
	ttl          time.Duration
}

func newWeChatOnboarder(wx *WeChatAdapter) *wechatOnboarder {
	return &wechatOnboarder{wx: wx, pollInterval: wechatOnboardPollInterval, ttl: wechatOnboardTTL}
}

func (o *wechatOnboarder) Status() WeChatOnboardView {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.session.view()
}

func (o *wechatOnboarder) Cancel() { o.replace(nil) }

func (o *wechatOnboarder) replace(sess *wechatOnboardSession) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.session != nil {
		o.session.cancel()
	}
	o.session = sess
}

func (o *wechatOnboarder) Start(ctx context.Context) (WeChatOnboardView, error) {
	baseURL, err := o.wx.effectiveBaseURL(parseWeChatConfig(o.wx.mgr.ConfigSnapshot(wechatKind).Config))
	if err != nil {
		return WeChatOnboardView{}, err
	}
	o.Cancel()

	var qr ilinkGetQRCodeResp
	if err := o.getJSON(ctx, baseURL, "/ilink/bot/get_bot_qrcode?bot_type="+wechatBotTypePersonal, &qr); err != nil {
		return WeChatOnboardView{}, fmt.Errorf("获取微信二维码失败：%w", err)
	}
	if code := ilinkResultCode(qr.Ret, qr.ErrCode); code != 0 {
		return WeChatOnboardView{}, fmt.Errorf("微信返回错误码 %d：%s", code, strings.TrimSpace(qr.ErrMsg))
	}
	qrDataURL, err := encodeWeChatQRDataURL(qr.QRCodeImgContent)
	if err != nil || strings.TrimSpace(qr.QRCode) == "" {
		return WeChatOnboardView{}, errors.New("微信未返回有效的二维码内容，请稍后重试")
	}

	expiresAt := time.Now().Add(o.ttl)
	pollCtx, cancel := context.WithDeadline(context.Background(), expiresAt)
	sess := &wechatOnboardSession{
		state:     wechatOnboardStateWaiting,
		baseURL:   baseURL,
		qrTicket:  strings.TrimSpace(qr.QRCode),
		qrDataURL: qrDataURL,
		expiresAt: expiresAt,
		cancel:    cancel,
	}
	view := sess.view()
	o.replace(sess)
	go o.poll(pollCtx, sess)
	return view, nil
}

func (o *wechatOnboarder) getJSON(ctx context.Context, baseURL, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("iLink-App-ClientVersion", wechatClientVersionHeader)
	resp, err := o.wx.httpClient.Do(req)
	if resp != nil {
		defer resp.Body.Close()
	}
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, wechatMaxRespBytes)).Decode(out)
}

func encodeWeChatQRDataURL(content string) (string, error) {
	c := strings.TrimSpace(content)
	if strings.HasPrefix(strings.ToLower(c), "data:image/png;base64,") {
		return c, nil
	}
	png, err := qrcode.Encode(c, qrcode.Medium, wechatOnboardQRSize)
	if err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(png), nil
}

func (o *wechatOnboarder) poll(ctx context.Context, sess *wechatOnboardSession) {
	defer sess.cancel()
	tick := time.NewTicker(o.pollInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				o.advance(sess, ilinkQRCodeStatusResp{Status: "expired"})
			}
			return
		case <-tick.C:
		}
		var st ilinkQRCodeStatusResp
		if err := o.getJSON(ctx, sess.baseURL, "/ilink/bot/get_qrcode_status?qrcode="+url.QueryEscape(sess.qrTicket), &st); err != nil {
			continue
		}
		if o.advance(sess, st) {
			return
		}
	}
}

// advance applies what WeChat says about sess's code and reports whether that
// ends it. A code that was cancelled or replaced no longer binds anything.
func (o *wechatOnboarder) advance(sess *wechatOnboardSession, st ilinkQRCodeStatusResp) (done bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.session != sess {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(st.Status)) {
	case "scaned", "scanned":
		sess.state = wechatOnboardStateScanned
	case "expired":
		sess.state, sess.errMsg = wechatOnboardStateExpired, "绑定二维码已过期，请重新生成。"
		return true
	case "confirmed":
		sess.state = wechatOnboardStateCompleted
		if err := o.bind(st); err != nil {
			sess.state, sess.errMsg = wechatOnboardStateError, scrubWeChatSecrets(err.Error(), st.BotToken)
		}
		return true
	}
	return false
}

func (o *wechatOnboarder) bind(st ilinkQRCodeStatusResp) error {
	botToken, userID := strings.TrimSpace(st.BotToken), strings.TrimSpace(st.ILinkUserID)
	if botToken == "" || userID == "" {
		return errors.New("微信未返回完整的登录凭据，请重试")
	}
	cfg := map[string]string{"ilink_bot_id": strings.TrimSpace(st.ILinkBotID), "ilink_user_id": userID}
	if base := strings.TrimSpace(st.BaseURL); base != "" {
		if _, err := validateWeChatBaseURL(base, o.wx.baseURLOverride != ""); err != nil {
			return fmt.Errorf("微信返回了不受信任的 baseurl，已拒绝绑定：%w", err)
		}
		cfg["base_url"] = base
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	o.wx.resetConsecutiveConflicts()
	enabled := true
	_, err = o.wx.mgr.Save(wechatKind, SaveRequest{
		Enabled:     &enabled,
		Config:      raw,
		Secrets:     map[string]string{"bot_token": botToken},
		ClearSecret: true, // the last account's context_token and poll position too
	})
	return err
}
