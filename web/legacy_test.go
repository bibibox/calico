package web

import (
	"io/fs"
	"os/exec"
	"strings"
	"testing"
)

const nodeHarness = `const a=require("assert"),js=process.argv[1],L=process.argv[2],o=L+".";
function S(init,fail){const m=new Map(Object.entries(init));return{m:m,get length(){return m.size},key:i=>[...m.keys()][i]??null,
getItem:k=>m.has(k)?m.get(k):null,setItem:(k,v)=>{if(fail.includes(k))throw Error("quota");m.set(k,String(v))},removeItem:k=>m.delete(k)}}
function run(h,s){const loc={hash:h,replace:u=>{loc.hash=u}},hist={state:null,replaceState:(x,y,u)=>{loc.hash=u}};
new Function("localStorage","location","history","document",js)(s,loc,hist,{currentScript:{dataset:{previousApp:L}}});return loc.hash}
a.equal(run("#/"+L+"/x?q=1#k",S({},[])),"#/calico/x?q=1#k");
a.equal(run("#/"+L+"x",S({},[])),"#/"+L+"x");
a.equal(run("#/"+L+"?q=1",new Proxy({},{get(){throw Error("denied")}})),"#/calico?q=1");
let encoded=S({[o+"last"]:JSON.stringify("#/"+L+"?tab=x")},[]);
run("",encoded);
a.equal(encoded.getItem("calico.last"), JSON.stringify("#/calico?tab=x"));
let s=S({[o+"theme"]:"dark",[o+"draft"]:"old","calico.draft":"new",[o+"snap.1"]:"c",[o+"last"]:"#/"+L+"/p?q=1",[o+"authToken"]:"t"},[]);
a.equal(run("#/home",s),"#/home");
a.deepStrictEqual(Object.fromEntries(s.m),{"calico.theme":"dark",[o+"draft"]:"old","calico.draft":"new",
[o+"snap.1"]:"c","calico.last":"#/calico/p?q=1","calico.authToken":"t"});
s=S({[o+"authToken"]:"t",[o+"draft"]:"d"},["calico.authToken","calico.draft"]);
run("",s);
a.deepStrictEqual(Object.fromEntries(s.m),{[o+"authToken"]:"t",[o+"draft"]:"d"});`

func TestMigrationScriptInNode(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node not installed")
	}
	html, err := fs.ReadFile(FS, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(html), `<script data-previous-app="`+LegacyName+`">`)
	if !ok {
		t.Fatal("missing storage migration")
	}
	js, _, ok := strings.Cut(rest, "</script>")
	if !ok {
		t.Fatal("unterminated storage migration")
	}
	if out, err := runNodeScript(t, t.TempDir(), nodeHarness, js, LegacyName); err != nil {
		t.Fatalf("node harness failed: %v\n%s", err, out)
	}
}
