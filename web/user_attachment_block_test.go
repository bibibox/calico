package web

import "testing"

// A Claude Code session logs the composer's image under 附件： as an [image:PATH] token (it took the upload path in
// as an image block; the log's reader already dropped the "[Image #N]" it opened the text with): the message shows
// that image, no file chip, the text alone, and one with no text is an image message, clipped by the overview too.
// Text is kept as written otherwise: an [Image #N] the user typed stays, and a Codex session's upload path shows alike.
func TestUserPartsClaudeImageAttachment(t *testing.T) {
	t.Parallel()
	script := `
const assert = require("node:assert/strict");
const esc = (s) => s, linkUserFiles = (s) => s, renderUserFileChipHtml = (p) => "<chip " + p + ">", renderVideoGroupHtml = () => "";
const tx = (k, fb) => fb, firstCleanThreadLine = (s) => s.split("\n")[0];
` + projJSCut(t, "14-files-lightbox.js", "  const IMG_EXT", "  const AUDIO_EXT") +
		projJSCut(t, "14-files-lightbox.js", "  const IMG_TOKEN", "  const thumbs") +
		projJSCut(t, "20-input-menus-boot.js", "  function splitUserAttachmentBlock(", "  function renderUserMedia(") +
		projJSCut(t, "12d-session-card.js", "  function sessTurnLabel(", "  // Shown with its heading") + `
const img = "~/.calico/images/91400b144da6a2a7ff4f.png", tok = "[image:" + img + "]";
const claude = parseUserParts("为啥我这个对话…\n\n附件：\n\n" + tok);
assert.deepEqual(claude.imgs, [img]);
assert.deepEqual(claude.files, []);
assert.equal(claude.attHtml, "");
assert.equal(claude.bodyRaw, "为啥我这个对话…");
const only = parseUserParts("附件：\n\n" + tok);
assert.deepEqual([only.imgs, only.files, only.bodyRaw], [[img], [], ""]);
assert.equal(sessTurnLabel("附件：\n\n" + tok + "\n" + tok.replace("914", "915")), "图片消息");
// Six images clipped by the overview (300 bytes), the last token cut: still an image message.
assert.equal(sessTurnLabel("附件：\n\n" + Array(5).fill(tok).join("\n") + "\n[image:~/.calico/ima …"), "图片消息");
const own = parseUserParts("[Image #1] 放大这块\n附件：\n" + tok); // an ACP session's [image:PATH] with the user's own mark
assert.deepEqual(own.imgs, [img]);
assert.equal(own.bodyRaw, "[Image #1] 放大这块");

const upload = "/Users/x/.calico/uploads/20261217/f50b8f-image.png";
const codex = parseUserParts("正文\n\n附件：\n" + upload);
assert.deepEqual(codex.imgs, [upload]);
assert.deepEqual(codex.files, []);
assert.equal(codex.bodyRaw, "正文");
const typed = parseUserParts("对比 [Image #1] 和 [Image #2] 的差异\n\n附件：\n/x/a.png\n/x/b.jpg");
assert.deepEqual(typed.imgs, ["/x/a.png", "/x/b.jpg"]);
assert.equal(typed.bodyRaw, "对比 [Image #1] 和 [Image #2] 的差异");
`
	if out, err := runNodeScript(t, t.TempDir(), script); err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
