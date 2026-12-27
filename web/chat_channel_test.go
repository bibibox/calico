package web

import "testing"

// The Telegram and WeChat cards: every text in both languages, the Hub's own
// texts in English, and the forms' parsing of proxies and user IDs.
func TestChatChannelCards(t *testing.T) {
	t.Parallel()
	const script = `
const fs = require("fs"), vm = require("vm");
const ctx = { localStorage: { getItem: () => null, setItem: () => {} }, navigator: { language: "en-US" } };
ctx.window = ctx;
vm.runInNewContext(fs.readFileSync("i18n.js", "utf8"), ctx);
const { D, localizeIntegrationField } = ctx.CalicoI18n;
const src = fs.readFileSync("js/07b-integrations.js", "utf8");
const eq = (name, got, want) => {
  if (JSON.stringify(got) !== JSON.stringify(want)) throw new Error(name + ": " + JSON.stringify(got) + ", want " + JSON.stringify(want));
};
const used = new Set(["src.wechat"]);
for (const m of src.matchAll(/tx\(\s*"((?:tg|wx|fs|int|common|projects)\.[A-Za-z0-9_.]*\w)"/g)) used.add(m[1]);
for (const lang of ["zh", "en"]) {
  eq("missing " + lang, [...used].filter((k) => !(k in D[lang])), []);
  eq("unused " + lang, Object.keys(D[lang]).filter((k) => /^(?:tg|wx)\./.test(k) && !used.has(k)), []);
}
const hub = JSON.parse(process.argv[1]);
eq("untranslated", hub.filter((s) => /[\u4e00-\u9fff]/.test(localizeIntegrationField(s, "en"))), []);
eq("bot name", localizeIntegrationField("@my_bot · 双向对话就绪", "en"), "@my_bot · Two-way chat ready");

const fn = (name) => src.match(new RegExp("function " + name + "\\([\\s\\S]*?\\n  \\}"))[0];
const { split, ids } = new Function(fn("splitProxyForSave") + fn("parseAllowedUserIDsInput") + "; return { split: splitProxyForSave, ids: parseAllowedUserIDsInput };")();
eq("proxy", split("socks5://alice:s3cr3t@127.0.0.1:1080"), { configProxy: "socks5://127.0.0.1:1080", secretProxy: "socks5://alice:s3cr3t@127.0.0.1:1080" });
eq("plain proxy", split("http://127.0.0.1:7890"), { configProxy: "http://127.0.0.1:7890", secretProxy: "" });
eq("ids", ids("12345, 67890，12345"), { ids: [12345, 67890], invalid: false });
eq("group id", ids("12345, -100").invalid, true);
process.stdout.write("OK");
`
	const hub = `["Telegram 机器人", "双向对话 · 支持群组与代理",
"在 Telegram 私聊或群里直接给 Calico 派活，回复与选项按钮自动同步，点一下就能拍板；只听允许名单里的人。",
"微信 ClawBot", "个人微信双向对话 · 扫码绑定",
"扫码绑定个人微信，发消息就能派活，回个序号就能拍板。微信只允许在你最后一条消息后的 24 小时内推送。",
"@my_bot · 单向通知就绪", "双向对话就绪", "双向对话就绪 · 24h 会话窗口剩余约 18 小时", "单向通知就绪 · 24h 会话窗口剩余约 3 小时",
"会话即将过期（剩余约 40 分钟）· 请给 ClawBot 发消息保活", "24h 会话窗口已过期 · 请用微信给 ClawBot 发任意消息续期",
"已绑定 · 待激活：请用微信给 ClawBot 发任意消息获取 context_token"]`
	if out, err := runNodeScriptOutput(t, "", script, hub); err != nil || string(out) != "OK" {
		t.Fatalf("%v\n%s", err, out)
	}
}
