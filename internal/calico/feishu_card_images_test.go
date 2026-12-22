package calico

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	larkcallback "github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

func writeCardPNG(t *testing.T, dir string, n uint8) string {
	t.Helper()
	p := filepath.Join(dir, fmt.Sprintf("sample-%d.PNG", n))
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: n, A: 255})
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

// Encode the pixel value in the returned key to verify both payload and order.
func mockCardUploads(t *testing.T, ff *fakeFeishuServer) {
	t.Helper()
	ff.mu.Lock()
	defer ff.mu.Unlock()
	ff.onPostImage = func(w http.ResponseWriter, r *http.Request) {
		f, _, err := r.FormFile("image")
		if err != nil {
			t.Errorf("image part: %v", err)
			return
		}
		defer f.Close()
		if got := r.FormValue("image_type"); got != "message" {
			t.Errorf("image_type = %q", got)
		}
		img, err := png.Decode(f)
		if err != nil {
			t.Errorf("uploaded image: %v", err)
			return
		}
		red, _, _, _ := img.At(0, 0).RGBA()
		fmt.Fprintf(w, `{"code":0,"data":{"image_key":"img_v3_sample_%d"}}`, red>>8)
	}
}

func cardUploadCount(ff *fakeFeishuServer) int {
	ff.mu.Lock()
	defer ff.mu.Unlock()
	n := 0
	for _, c := range ff.calls {
		if c.Method == http.MethodPost && c.Path == "/open-apis/im/v1/images" {
			n++
		}
	}
	return n
}

func checkCardImages(t *testing.T, raw string, want ...string) {
	t.Helper()
	var card parsedFeishuCard
	if err := json.Unmarshal([]byte(raw), &card); err != nil || card.Schema != "2.0" {
		t.Fatalf("invalid card: %v\n%s", err, raw)
	}
	var keys []string
	for _, el := range card.Body.Elements {
		if el["tag"] != "img" {
			continue
		}
		alt, _ := el["alt"].(map[string]any)
		if alt["tag"] != "plain_text" || alt["content"] != "附件" || el["preview"] == false {
			t.Errorf("invalid image component: %v", el)
		}
		key, _ := el["img_key"].(string)
		keys = append(keys, key)
	}
	if !slices.Equal(keys, want) {
		t.Fatalf("image keys = %v, want %v\n%s", keys, want, raw)
	}
}

func TestFeishuReplyCardImages(t *testing.T) {
	t.Parallel()
	for _, n := range []int{1, 5, maxReplyFiles} {
		t.Run(fmt.Sprintf("%d attachments", n), func(t *testing.T) {
			s, sp, _, ff, _ := setupFeishuTestHarness(t)
			mockCardUploads(t, ff)
			e := &Entry{ID: "e_preview", Text: "Which version?", Options: []string{"First", "Second", "Neither"}}
			var want []string
			for i := 1; i <= n; i++ {
				p := writeCardPNG(t, s.home, uint8(i))
				if i == 1 {
					p = "~/" + filepath.Base(p)
				}
				e.Files = append(e.Files, p)
				want = append(want, fmt.Sprintf("img_v3_sample_%d", i))
			}
			receipts := sp.integrations.SendReply(context.Background(), e, "")
			if len(receipts) != 1 || receipts[0].ExternalID == "" {
				t.Fatalf("SendReply: %+v", receipts)
			}
			rec, err := getIntegrationMessage(sp.db, e.ID, feishuKind)
			if err != nil || rec == nil || !slices.Equal(rec.imageKeys, want) || e.feishuImageKeys != nil {
				t.Fatalf("unexpected image mapping: %+v, %v", rec, err)
			}
			posts := postMessageCalls(ff)
			if len(posts) != 1 || cardUploadCount(ff) != n {
				t.Fatalf("got %d cards, %d uploads", len(posts), cardUploadCount(ff))
			}
			raw := extractCardContent(posts[0].Body)
			checkCardImages(t, raw, want...)
			if strings.Count(raw, `"action":"pick_opt"`) != 3 || !strings.Contains(raw, "inline_reply") || strings.Contains(raw, s.home) {
				t.Fatalf("unexpected decision card: %s", raw)
			}
		})
	}
}

func TestFeishuBatchCardImages(t *testing.T) {
	t.Parallel()
	s, sp, fa, ff, sink := setupFeishuTestHarness(t)
	mockCardUploads(t, ff)
	first, second, third := writeCardPNG(t, s.home, 1), writeCardPNG(t, s.home, 2), writeCardPNG(t, s.home, 3)
	sp.mu.Lock()
	sp.st.Settings.NotifyLevel = "normal"
	sp.addEntryLocked("calico", mainThread, "First update", "", "")
	sp.addEntryLocked("calico", mainThread, "Second update", "", "")
	opt := sp.addEntryReplyLocked("calico", mainThread, "Choose", "", "", nil, []string{"A", "B"}, false, first, second)
	ack := sp.addEntryReplyLocked("calico", mainThread, "Review", "", "", nil, nil, true, third)
	batch := slices.Clone(sp.notifyBuf)
	sp.mu.Unlock()
	ctx := context.Background()
	if err := fa.SendNotices(ctx, batch, ""); err != nil {
		t.Fatal(err)
	}
	posts := postMessageCalls(ff)
	if len(posts) != 3 || cardUploadCount(ff) != 3 {
		t.Fatalf("got %d cards, %d uploads", len(posts), cardUploadCount(ff))
	}
	checkCardImages(t, extractCardContent(posts[0].Body))
	checkCardImages(t, extractCardContent(posts[1].Body), "img_v3_sample_1", "img_v3_sample_2")
	checkCardImages(t, extractCardContent(posts[2].Body), "img_v3_sample_3")
	if !strings.Contains(extractCardContent(posts[1].Body), `"action":"pick_opt"`) ||
		!strings.Contains(extractCardContent(posts[2].Body), `"action":"ack"`) {
		t.Fatal("lost decision buttons")
	}
	for _, e := range []*Entry{opt, ack} {
		rec, err := getIntegrationMessage(sp.db, e.ID, feishuKind)
		if err != nil || rec == nil || rec.Resolved || rec.ExternalID == "" {
			t.Fatalf("missing mapping for %s: %+v, %v", e.ID, rec, err)
		}
		if e.Check {
			res, err := fa.handleCardAction(ctx, &larkcallback.CardActionTriggerEvent{
				Event: &larkcallback.CardActionTriggerRequest{
					Operator: &larkcallback.Operator{OpenID: "ou_allowed_owner"},
					Context:  &larkcallback.Context{OpenMessageID: rec.ExternalID},
					Action:   &larkcallback.CallBackAction{Value: map[string]any{"action": "ack", "entry_id": e.ID}},
				},
			}, sink)
			if err != nil || res == nil || res.Card == nil {
				t.Fatalf("ack: %+v, %v", res, err)
			}
			raw, _ := json.Marshal(res.Card.Data)
			checkCardImages(t, string(raw), "img_v3_sample_3")
		} else {
			if err := fa.SyncResolved(ctx, OutboundReceipt{ExternalID: rec.ExternalID}, "Selected A"); err != nil {
				t.Fatal(err)
			}
			patch := ff.waitForCall(t, func(c fakeFeishuCall) bool { return c.Method == http.MethodPatch })
			checkCardImages(t, extractCardContent(patch.Body), "img_v3_sample_1", "img_v3_sample_2")
		}
	}
	if cardUploadCount(ff) != 3 {
		t.Fatal("resolving a card uploaded the files again")
	}
}

func TestFeishuCardImageFallback(t *testing.T) {
	t.Parallel()
	s, _, fa, ff, _ := setupFeishuTestHarness(t)
	ctx := context.Background()
	p := writeCardPNG(t, s.home, 7)
	other := filepath.Join(s.home, "notes.txt")
	fake := filepath.Join(s.home, "renamed.png")
	empty := filepath.Join(s.home, "empty.jpg")
	large := filepath.Join(s.home, "large.png")
	for _, path := range []string{other, fake, empty, large} {
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(fake, []byte("private text"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(large, feishuMaxImageBytes+1); err != nil {
		t.Fatal(err)
	}

	e := &Entry{ID: "e_review", Text: "Review the report", Check: true,
		Files: []string{other, fake, empty, large, s.home + "/missing.png", "https://example.org/example.png"}}
	if _, err := fa.SendReply(ctx, e, ""); err != nil {
		t.Fatal(err)
	}
	if n := cardUploadCount(ff); n != 0 {
		t.Fatalf("unexpected uploads: %d", n)
	}
	for _, response := range []string{
		`{"code":234039,"msg":"resolution exceeds limit"}`,
		`{"code":0}`,
		`{"code":0,"data":{"image_key":"invalid key"}}`,
	} {
		ff.mu.Lock()
		ff.onPostImage = func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(response))
		}
		ff.mu.Unlock()
		e.Files = []string{p}
		if _, err := fa.SendReply(ctx, e, ""); err != nil {
			t.Fatal(err)
		}
	}
	posts := postMessageCalls(ff)
	if len(posts) != 4 || cardUploadCount(ff) != 3 {
		t.Fatalf("got %d cards, %d uploads", len(posts), cardUploadCount(ff))
	}
	for _, post := range posts {
		raw := extractCardContent(post.Body)
		checkCardImages(t, raw)
		if !strings.Contains(raw, e.Text) || !strings.Contains(raw, `"action":"ack"`) ||
			!strings.Contains(raw, "<font color='grey'>[附件 · 请在 Calico 查看]</font>") || strings.Contains(raw, s.home) || strings.Contains(raw, "notes.txt") {
			t.Fatalf("unexpected fallback card: %s", raw)
		}
	}

	mockCardUploads(t, ff)
	ff.mu.Lock()
	upload := ff.onPostImage
	ff.onPostImage = func(w http.ResponseWriter, r *http.Request) {
		if cardUploadCount(ff) == 5 {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"code":99991672,"msg":"permission denied"}`))
			return
		}
		upload(w, r)
	}
	ff.mu.Unlock()
	e.Files = []string{p, other, writeCardPNG(t, s.home, 9), writeCardPNG(t, s.home, 8)}
	if _, err := fa.SendReply(ctx, e, ""); err != nil {
		t.Fatal(err)
	}
	raw := extractCardContent(postMessageCalls(ff)[4].Body)
	checkCardImages(t, raw, "img_v3_sample_7", "img_v3_sample_8")
	if !strings.Contains(raw, `"action":"ack"`) || !strings.Contains(raw, "[附件 · 请在 Calico 查看]") || strings.Contains(raw, s.home) {
		t.Fatalf("unexpected mixed card: %s", raw)
	}
}

func TestFeishuInlineCardImages(t *testing.T) {
	t.Parallel()
	s, _, fa, ff, _ := setupFeishuTestHarness(t)
	mockCardUploads(t, ff)
	p, q, unattached := writeCardPNG(t, s.home, 1), writeCardPNG(t, s.home, 2), writeCardPNG(t, s.home, 3)
	e := &Entry{
		ID: "e_inline", Check: true, Files: []string{p, q},
		Text: "Review\n![A](" + p + ")\n[image:" + q + "]\n![B](" + unattached + ")\n" +
			"![C](https://example.org/chart.png)\n![D](img_v3_existing)",
	}
	if _, err := fa.SendReply(context.Background(), e, ""); err != nil {
		t.Fatal(err)
	}
	raw := extractCardContent(postMessageCalls(ff)[0].Body)
	checkCardImages(t, raw)
	if cardUploadCount(ff) != 2 || strings.Contains(raw, s.home) ||
		!strings.Contains(raw, "![A](img_v3_sample_1)") || !strings.Contains(raw, "![附件](img_v3_sample_2)") ||
		!strings.Contains(raw, "![D](img_v3_existing)") || !strings.Contains(raw, "https://example.org/chart.png") ||
		strings.Contains(raw, "![C]") || !strings.Contains(raw, `"action":"ack"`) {
		t.Fatalf("unexpected inline card: %s", raw)
	}
}

func TestFeishuCardImageSummary(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ text, want string }{
		{"![Chart](preview.png)\nWhich option?", "Chart"},
		{"![](preview.png)\nWhich option?", "Which option?"},
		{"**Review** ![Chart](preview.png) today", "Review Chart today"},
	} {
		e := &Entry{Text: tc.text, Check: true, Files: []string{"preview.png"}, feishuImageKeys: []string{"img_v3_preview"}}
		raw, err := marshalCardJSON(buildFeishuEntryCard(e, "", ""))
		if err != nil {
			t.Fatal(err)
		}
		doc := parseCardDoc(t, raw)
		if got := doc.Config.Summary.Content; got != tc.want {
			t.Errorf("config.summary.content = %q, want %q", got, tc.want)
		}
		if body, _ := doc.Body.Elements[0]["content"].(string); !strings.Contains(body, "](img_v3_preview)") {
			t.Errorf("missing inline image in body: %q", body)
		}
	}
	batch := buildFeishuNoticesCard([]notice{{text: "Earlier"}, {text: "![Chart](img_v3_preview)"}}, "", "")
	if got := parseCardDoc(t, batch).Config.Summary.Content; got != "Chart" {
		t.Errorf("batch summary = %q, want Chart", got)
	}
}

func TestFeishuCardImageMixedCode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ ref, key, want string }{
		{"![Demo](preview.png)", "img_v3_preview", "![Demo](img_v3_preview)"},
		{"[image:preview.png]", "img_v3_preview", "![附件](img_v3_preview)"},
		{"[image:preview.png]", "", "<font color='grey'>[图片 · 请在 Calico 查看]</font>"},
	} {
		code := " `" + tc.ref + "` and ``" + tc.ref + "``\n" +
			"```md\n" + tc.ref + "\n```\n" +
			"~~~\n" + tc.ref + "\n~~~\n"
		e := &Entry{Text: tc.ref + code + tc.ref, Files: []string{"preview.png"}, feishuImageKeys: []string{tc.key}}
		if got, want := feishuCardImageText(e), tc.want+code+tc.want; got != want {
			t.Errorf("rewritten text = %q, want %q", got, want)
		}
	}
}

func TestFeishuCardImageFormats(t *testing.T) {
	t.Parallel()
	s, _, fa, ff, _ := setupFeishuTestHarness(t)
	ff.mu.Lock()
	ff.onPostImage = func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":0,"data":{"image_key":"img_v3_format"}}`))
	}
	ff.mu.Unlock()
	for _, tc := range []struct{ file, header, want string }{
		{"little.tif", "II*\x00", "img_v3_format"},
		{"big.tiff", "MM\x00*", "img_v3_format"},
		{"heic.heic", "\x00\x00\x00\x18ftypheic", "img_v3_format"},
		{"heix.heic", "\x00\x00\x00\x18ftypheix", "img_v3_format"},
		{"mif1.heic", "\x00\x00\x00\x18ftypmif1", "img_v3_format"},
		{"msf1.heic", "\x00\x00\x00\x18ftypmsf1", "img_v3_format"},
		{"short.heic", "\x00\x00\x00\x18ftypmif", ""},
		{"video.heic", "\x00\x00\x00\x18ftypmp42", ""},
	} {
		p := filepath.Join(s.home, tc.file)
		if err := os.WriteFile(p, []byte(tc.header), 0600); err != nil {
			t.Fatal(err)
		}
		e := &Entry{Check: true, Files: []string{p}}
		if got := fa.uploadCardImages(context.Background(), fa.activeClient, e); len(got) != 1 || got[0] != tc.want {
			t.Errorf("%s: keys = %q, want [%q]", tc.file, got, tc.want)
		}
	}
}

// feishuHandlerTransport serves SDK requests straight from the fake server's
// handler, with no sockets, so a synctest bubble controls every wait.
type feishuHandlerTransport struct{ h http.Handler }

func (tr feishuHandlerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		defer r.Body.Close()
	}
	rec := httptest.NewRecorder()
	tr.h.ServeHTTP(rec, r.Clone(r.Context()))
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	return rec.Result(), nil
}

func TestFeishuCardImageUploadBudget(t *testing.T) {
	t.Parallel()
	s, _, fa, ff, _ := setupFeishuTestHarness(t)
	e := &Entry{ID: "e_timeout", Text: "Review", Check: true,
		Files: []string{writeCardPNG(t, s.home, 1), writeCardPNG(t, s.home, 2)}}
	// The budget is half the remaining deadline. Run the send on the bubble's
	// fake clock so host load cannot eat the 1s upload or 1s card window.
	fa.httpClient = &http.Client{Transport: feishuHandlerTransport{ff.srv.Config.Handler}}
	client := fa.newSDKClient("cli_test_app", "sec_valid_feishu_test", "cn")
	fa.mu.Lock()
	fa.activeClient = client
	fa.mu.Unlock()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		ff.mu.Lock()
		ff.onPostImage = func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-ctx.Done():
			}
		}
		ff.mu.Unlock()
		if _, err := fa.SendReply(ctx, e, ""); err != nil {
			t.Fatal(err)
		}
	})
	posts := postMessageCalls(ff)
	if len(posts) != 1 || cardUploadCount(ff) != 1 {
		t.Fatalf("got %d cards, %d uploads, want one timed-out upload and one card", len(posts), cardUploadCount(ff))
	}
	raw := extractCardContent(posts[0].Body)
	checkCardImages(t, raw)
	if !strings.Contains(raw, `"action":"ack"`) || !strings.Contains(raw, "[附件 · 请在 Calico 查看]") {
		t.Fatalf("missing fallback or button: %s", raw)
	}
}

func TestFeishuCardImageSendErrors(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		status int
		code   int
	}{
		{400, 230099},
		{400, 230025},
		{429, 230020},
		{500, 500},
	} {
		t.Run(fmt.Sprint(tt.code), func(t *testing.T) {
			s, sp, fa, ff, _ := setupFeishuTestHarness(t)
			mockCardUploads(t, ff)
			p := writeCardPNG(t, s.home, 5)
			sp.mu.Lock()
			e := sp.addEntryReplyLocked("calico", mainThread, "Choose", "", "", nil, []string{"A", "B"}, false, p)
			sp.mu.Unlock()
			ff.mu.Lock()
			ff.onPostMessage = func(r *http.Request, body string) (int, string, bool) {
				if len(postMessageCalls(ff)) == 1 {
					return tt.status, fmt.Sprintf(`{"code":%d,"msg":"rejected"}`, tt.code), true
				}
				return 0, "", false
			}
			ff.mu.Unlock()
			err := fa.SendNotices(context.Background(), []notice{{entryID: e.ID, options: e.Options}}, "")
			posts := postMessageCalls(ff)
			if cardUploadCount(ff) != 1 {
				t.Fatalf("uploads = %d, want 1", cardUploadCount(ff))
			}
			if tt.status == 500 {
				if err == nil || len(posts) != 1 {
					t.Fatalf("ambiguous failure: posts=%d err=%v", len(posts), err)
				}
				return
			}
			if err != nil || len(posts) != 2 {
				t.Fatalf("posts=%d err=%v", len(posts), err)
			}
			checkCardImages(t, extractCardContent(posts[0].Body), "img_v3_sample_5")
			retry := extractCardContent(posts[1].Body)
			if tt.status == 429 {
				checkCardImages(t, retry, "img_v3_sample_5")
			} else {
				checkCardImages(t, retry)
			}
			if !strings.Contains(retry, `"action":"pick_opt"`) {
				t.Fatalf("missing buttons: %s", retry)
			}
		})
	}
}

func TestFeishuCardImageSizeBudget(t *testing.T) {
	t.Parallel()
	s, _, fa, ff, _ := setupFeishuTestHarness(t)
	mockCardUploads(t, ff)
	e := &Entry{ID: "e_long"}
	for i := range maxReplyOptions {
		e.Options = append(e.Options, fmt.Sprint(i)+strings.Repeat("\U0001F642", maxReplyOptionRunes-1))
	}
	for i := range maxReplyFiles {
		e.Files = append(e.Files, writeCardPNG(t, s.home, uint8(i)))
	}
	half := strings.Repeat("\U0001F642", feishuCardMaxBodyRunes/2-100)
	e.Text = "Start " + half + "\n![Middle](" + e.Files[0] + ")\n" + half + "\nEnd"
	if _, err := fa.SendReply(context.Background(), e, ""); err != nil {
		t.Fatal(err)
	}
	post := postMessageCalls(ff)[0]
	raw := extractCardContent(post.Body)
	if len(post.Body) > 30*1024 || strings.Count(raw, `"tag":"img"`) != maxReplyFiles ||
		strings.Count(raw, `"action":"pick_opt"`) != maxReplyOptions || !strings.Contains(raw, "Start") || !strings.Contains(raw, "End") {
		t.Fatalf("invalid card size or missing content (%d bytes)", len(post.Body))
	}
}

func TestFeishuCardImageCodeExamples(t *testing.T) {
	t.Parallel()
	for _, example := range []string{"`![Example](preview.png)`", "```md\n![Example](preview.png)\n```"} {
		e := &Entry{ID: "e_code", Check: true, Text: example, Files: []string{"preview.png"}, feishuImageKeys: []string{"img_v3_preview"}}
		raw, _ := decodeFeishuCardForTest(t, buildFeishuEntryCard(e, "", ""))
		checkCardImages(t, raw, "img_v3_preview")
		if !strings.Contains(raw, "![Example](preview.png)") {
			t.Fatalf("code example was rewritten: %s", raw)
		}
	}
}

func TestFeishuCardImageMappingUpgrade(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "messages.db")
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacy.Exec(`CREATE TABLE integration_messages (
		entry_id TEXT NOT NULL, kind TEXT NOT NULL, chat_id TEXT NOT NULL, external_id TEXT NOT NULL,
		resolved INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, PRIMARY KEY (entry_id, kind));
		INSERT INTO integration_messages VALUES ('old', 'feishu', 'chat', 'known', 1, 1)`)
	legacy.Close()
	if err != nil {
		t.Fatal(err)
	}
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	old, err := getIntegrationMessage(db, "old", feishuKind)
	if err != nil || old == nil || !old.Resolved || old.ExternalID != "known" || len(old.imageKeys) != 0 {
		t.Fatalf("legacy mapping: %+v, %v", old, err)
	}
	keys := []string{"img_v3_first", "", "img_v3_last"}
	if err := saveIntegrationMessage(db, IntegrationMessage{EntryID: "new", Kind: feishuKind, ExternalID: "sent", imageKeys: keys}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err := getIntegrationMessageByExternal(reopened, feishuKind, "sent")
	if err != nil || got == nil || !slices.Equal(got.imageKeys, keys) {
		t.Fatalf("reopened mapping: %+v, %v", got, err)
	}
}

func TestFeishuCardImageResolvedDuringUpload(t *testing.T) {
	t.Parallel()
	s, sp, fa, ff, _ := setupFeishuTestHarness(t)
	p := writeCardPNG(t, s.home, 1)
	sp.mu.Lock()
	e := sp.addEntryReplyLocked("calico", mainThread, "Review", "", "", nil, nil, true, p)
	sp.mu.Unlock()
	ff.mu.Lock()
	ff.onPostImage = func(w http.ResponseWriter, r *http.Request) {
		sp.dismissWithoutSync(e.ID)
		_, _ = w.Write([]byte(`{"code":0,"data":{"image_key":"img_v3_resolved"}}`))
	}
	ff.mu.Unlock()
	if err := fa.SendNotices(context.Background(), []notice{{entryID: e.ID, check: true}}, ""); err != nil {
		t.Fatal(err)
	}
	if cardUploadCount(ff) != 1 || len(postMessageCalls(ff)) != 0 {
		t.Fatal("expected one upload without a stale decision card")
	}
}

func TestFeishuInstantReplyResolvedDuringUpload(t *testing.T) {
	t.Parallel()
	s, sp, _, ff, _ := setupFeishuTestHarness(t)
	webhook := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("resolved entry reached the fallback webhook")
	}))
	defer webhook.Close()
	p := writeCardPNG(t, s.home, 1)
	sp.mu.Lock()
	sp.st.Settings.NotifyWebhook = webhook.URL
	sp.st.Settings.AlwaysNotify = true
	e := *sp.addEntryReplyLocked("calico", mainThread, "Review", "", "", nil, nil, true, p)
	queued := sp.reserveInstantNoticeLocked(e.ID)
	sp.mu.Unlock()
	if !queued {
		t.Fatal("missing instant notice")
	}
	ff.mu.Lock()
	ff.onPostImage = func(w http.ResponseWriter, r *http.Request) {
		// Resolve via the mapping so the queued notice is still present.
		if err := saveIntegrationMessage(sp.db, IntegrationMessage{
			EntryID: e.ID, Kind: feishuKind, ExternalID: "om_resolved", Resolved: true,
		}); err != nil {
			t.Error(err)
		}
		_, _ = w.Write([]byte(`{"code":0,"data":{"image_key":"img_v3_resolved"}}`))
	}
	ff.mu.Unlock()
	sp.sendInstantReply(&e, "", queued)
	sp.mu.Lock()
	if len(sp.notifyBuf) != 0 {
		t.Errorf("resolved notice still queued: %+v", sp.notifyBuf)
	}
	sp.mu.Unlock()
	sp.sendNotifications()
	if cardUploadCount(ff) != 1 || len(postMessageCalls(ff)) != 0 {
		t.Fatal("expected one upload without a stale decision card")
	}
}
