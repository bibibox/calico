package web

import (
	"strings"
	"testing"
)

func TestProjectReviewNotesAndCompare(t *testing.T) {
	var src strings.Builder
	src.WriteString(`
const assert=require("node:assert/strict");
const po={pid:"p1"}, dom={"#por-list":{}, "#por-foot":{}, "#por-modal":{open:true, addEventListener(){}, querySelectorAll:()=>[]}};
const $=k=>dom[k], tx=(k, s)=>s, esc=String, projTitle=s=>s.session;
`)
	for _, name := range []string{"js/07l-project-review-dialog.js", "js/07l-project-review-frame.js", "js/07l-project-review-view.js", "js/07l-project-review.js"} {
		b, err := rawFS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		src.Write(b)
	}
	src.WriteString(`
const original='<h1 id="title">Report</h1><p>Hello</p>';
const a=porMarkup(original+'<!-- <h2> --><script>const html="<div>";</script><style>#x{color:red}</style>');
assert.equal(a.tags.size,2);
assert.match(a.html,/^<h1 data-calico-src="0"/);
const later=porMarkup('<aside title="2 > 1">Hi</aside><h1 id="title">Report 2</h1><p>Hello</p>');
const heading={...a.tags.get(0),x:.25,y:.5,w:0,h:0};
assert.equal(porLocate(heading,later.tags,false).offset,later.html.split("<h1")[0].replace(' data-calico-src="0"','').length);
assert.equal(porLocate(heading,porMarkup("<h1>Unrelated</h1>").tags,false),null);
const repeated=porMarkup("<p>Hello</p><p>Hello</p>");
assert.equal(porLocate(a.tags.get(original.indexOf("<p>")),repeated.tags,false),null);
assert.equal(porLocate({x:.1,y:.2,w:.3,h:.4},later.tags,false),null);
// Node has no HTML parser. Supply the parsed meta nodes for each fixture
// and verify the guard uses the template content, never a live document.
let metaNodes=[], parsedSource;
const f={setAttribute(k,v){this[k]=v},ownerDocument:{createElement(name){
 assert.equal(name,"template");
 return {set innerHTML(html){parsedSource=html},content:{querySelectorAll(selector){
  assert.equal(selector,"meta[http-equiv]");
  return metaNodes.map(value=>({getAttribute:key=>key==="http-equiv" ? value : null}));
 }}};
}}};
porFrame(f,"<h1>Page</h1>");
assert.equal(f.sandbox,"allow-scripts");
assert.ok(!f.sandbox.includes("allow-same-origin"));
assert.match(f.srcdoc,/default-src 'none'/);
porFrame(f,'<meta http-equiv="Refresh" content="0;url=/bad"><h1>OK</h1>');
assert.ok(!f.srcdoc.includes("/bad") && f.srcdoc.includes("<h1>OK</h1>"));
for (const comment of ["<!-->", "<!--->", "<!-- text --!>"]) {
 const page = comment+'<meta http-equiv=refresh content="0;url=/bad"><h1>OK</h1>';
 assert.ok(!porMarkup(page).html.includes("/bad"));
 assert.ok(porMarkup(page).tags.has(page.indexOf("<h1>")));
}
metaNodes=["ReFrEsH"];
for (const prefix of ['</p title="<!--">','<?test title="<!--">', '<style></style x>', '<svg><style>']) {
 const input=prefix+'<meta http-equiv=refresh content=0;url=//x>-->';
 for (const annotate of [false,true]) {
   porFrame(f,annotate ? porMarkup(input).html : input, annotate ? ()=>{} : null);
   assert.equal(f.sandbox,"");
   assert.match(f.srcdoc,/已停止预览/);
   assert.ok(!f.srcdoc.includes("//x"));
 }
}
metaNodes=[];
// A template can miss a redirect that becomes active in a full document.
for (const input of [
 '<col></p title="<!--"><meta http-equiv=refresh content=0;url=//x>-->',
 '<noscript><p title="</noscript><meta http-equiv=refresh content=0;url=//x>">',
 '<col></p title="<!--"><meta HTTP-EQUIV = r&#101;fresh><meta http-equiv=refresh>-->'
]) {
 for (const annotate of [false,true]) {
   const csp='<meta http-equiv = "Content-Security-Policy" content="default-src https:">';
   const raw=csp+input;
   porFrame(f,annotate ? porMarkup(raw).html : raw, annotate ? ()=>{} : null);
   assert.ok(f.srcdoc.includes(csp));
   assert.equal((f.srcdoc.match(/http&#45;equiv/gi)||[]).length,input.match(/http-equiv/gi).length);
   assert.doesNotMatch(f.srcdoc,/http-equiv\s*=\s*r/i);
 }
}
for (const example of ['<p>&lt;meta http-equiv=refresh&gt;</p>', '<!--[if IE]><meta http-equiv="X-UA-Compatible" content="IE=edge"><![endif]-->']) {
 for (const annotate of [false,true]) {
   const input='<meta charset=utf-8>'+example+'<p>Visible</p>';
   const html=annotate ? porMarkup(input).html : input;
   parsedSource=null;
   porFrame(f,html,annotate ? ()=>{} : null);
   assert.equal(parsedSource,html);
   assert.equal(f.sandbox,"allow-scripts");
   assert.ok(f.srcdoc.replaceAll("&#45;","-").includes(html));
 }
}
// Attribute selectors in inline scripts and style sheets must survive
// even when a literal directive elsewhere in the document needs escaping.
const selector='meta[http-equiv="X-UA-Compatible"]';
const script="<script>document.querySelector('"+selector+"');</script>";
const style="<style>"+selector+"{display:none}</style>";
const page='<meta charset=utf-8>'+style+script+'<p>&lt;meta http-equiv=refresh&gt;</p>';
for (const annotate of [false,true]) {
 porFrame(f,annotate ? porMarkup(page).html : page, annotate ? ()=>{} : null);
 assert.ok(f.srcdoc.includes(script) && f.srcdoc.includes(style));
 assert.ok(f.srcdoc.includes("http&#45;equiv=refresh"));
}
for (const value of ['"Content-Security-Policy"', "'content-security-policy'", 'CONTENT-SECURITY-POLICY']) {
 const csp='<meta http-equiv =   '+value+' content="default-src https:">';
 porFrame(f,csp+'<p>OK</p>');
 assert.equal(f.sandbox,"allow-scripts");
 assert.ok(f.srcdoc.includes(csp));
}
let navigate;
new Function("window","parent","addEventListener","MessageChannel","("+porBridge.toString()+")(false)")(
  {navigation:{addEventListener:(_,fn)=>{navigate=fn}}},{postMessage(){}},()=>{},class{port1={postMessage(){}}});
const event=new Event("navigate",{cancelable:true});
event.preventDefault=()=>{};
navigate(event);
assert.ok(event.defaultPrevented,"page cannot replace navigation cancellation");
const d=porDiff("a\nb\nc\nd","a\nc\nD\nE");
assert.deepEqual(d.rows.map(x=>[x.plus,x.line,x.text]),[[false,2,"b"],[false,4,"d"],[true,3,"D"],[true,4,"E"]]);
const common="<style>"+"x".repeat(600)+"</style><h1>";
const long=porDiff(common+"64</h1>",common+"128</h1>");
assert.match(long.rows[0].text,/^….*64<\/h1>/);
assert.match(long.rows[1].text,/^….*128<\/h1>/);
const big=porDiff("a\n".repeat(1500),"b\n".repeat(1500));
assert.ok(big.block && big.rows.length<=100);
assert.equal(porDiff("unchanged","unchanged").rows.length,0);

const actions=[],sent=[];
let stored, confirmMissing=false, loseRelease=false;
const askUser=async()=>confirmMissing;
async function api(url,opts) {
  assert.equal(url,"/review");
  assert.equal(opts.local,true);
  actions.push(opts.body.action);
  if (loseRelease && opts.body.action==="release") throw new Error("offline");
  stored=structuredClone(opts.body.notes);
  return {revision:opts.body.revision+1};
}
async function sendProjectReview(s,t) {
  assert.equal(s.session,"origin");
  assert.ok(stored.every(n=>n.sent ? !n.check : n.check), "reserve before dispatch");
  sent.push(t);
  if (sent.length===1) throw Object.assign(new Error("failed"),{reviewRefused:true});
  if (sent.length===2) throw new Error("lost receipt");
}
(async () => {
 const v={source:{kind:"claude",session:"origin"},id:2,n:1,hash:"abcd",path:"~/report.html",captured:100,revision:0,
  notes:[{id:"n1",text:"Title",anchor:heading},{id:"n2",text:"Area",anchor:{x:.1,y:.2,w:.3,h:.4}},{id:"n0",text:"Done",anchor:heading,sent:true}]};
 const state=por={v,pid:"p1",versions:[v],missing:[],tags:a.tags,text:original,url:"/review"};
 await assert.rejects(()=>porSend(state),/failed/);
 assert.deepEqual(actions,["reserve","release"]);
 assert.equal(v.notes.filter(n=>!n.sent).length,2);
 assert.ok(stored.every(n=>!n.check), "a refusal restores drafts");
 await assert.rejects(()=>porSend(state),/lost receipt/);
 assert.equal(stored.filter(n=>n.check).length,2);
 v.notes=structuredClone(stored);
 porList(state);
 assert.match($("#por-list").innerHTML,/待核对/);
 assert.doesNotMatch($("#por-foot").innerHTML,/data-por="send"/);
 await porResolve(state,false); // user cancels
 await porSend(state);
 assert.equal(sent.length,2,"reopening and cancelling do not allow a resend");
 confirmMissing=true;
 await porResolve(state,false);
 assert.equal(sent.length,2,"restoring a draft does not send it");
 assert.match($("#por-foot").innerHTML,/data-por="send"/);
 await porSend(state);
 assert.equal(v.notes.filter(n=>!n.sent).length,0);
 await porSend(state);
 assert.equal(sent.length,3);
 assert.match(sent[1],/report\.html.*abcd/s);
 assert.match(sent[1],/<h1> #title .*L1:1.*Title.*30\.0% × 40\.0%.*Area/s);
 assert.doesNotMatch(sent[1],/Done/);
 v.notes.push({id:"n3",text:"Another",anchor:heading});
 loseRelease=true;
 await assert.rejects(()=>porSend(state),/已发送/);
 assert.equal(stored.filter(n=>n.check).length,1);
 assert.doesNotMatch($("#por-foot").innerHTML,/data-por="send"/);
 loseRelease=false;
 v.notes.push({id:"n4",text:"Next",anchor:heading});
 await porResolve(state,true);
 assert.deepEqual(stored.filter(n=>!n.sent).map(n=>n.id),["n4"],"mark only the reserved batch received");
 assert.equal(sent.length,4);
 console.log("ok");
})().catch(e=>{console.error(e); process.exitCode=1});
`)
	out, err := runNodeScriptOutput(t, "", src.String())
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("%v\n%s", err, out)
	}
}
