package calico

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// Each msgSync names its patches (sync) and counts them (seq), so a viewer can tell an increment on top of
// the patch it holds from one of another sync (the snapshot's, an earlier connection's).
func TestMsgSyncPatchVersions(t *testing.T) {
	t.Parallel()
	tr := &transcript{format: "acp", tools: map[string]*Message{}}
	tr.add(&Message{Kind: "user", Text: "q"})
	tr.add(&Message{Kind: "assistant", Text: "a"})

	var ms msgSync
	p0 := ms.patch(tr)
	if p0 == nil || p0.Sync == 0 || p0.Seq != 1 || p0.From != p0.Base {
		t.Fatalf("first patch: the whole view, seq 1 of its sync: %+v", p0)
	}
	if p := ms.patch(tr); p != nil {
		t.Fatalf("nothing changed, nothing sent (and no seq spent): %+v", p)
	}
	tr.msgs[len(tr.msgs)-1].Text += "b"
	p1 := ms.patch(tr)
	if p1 == nil || p1.Pos == nil || p1.Sync != p0.Sync || p1.Seq != 2 {
		t.Fatalf("append delta follows seq 1 of the same sync: %+v", p1)
	}
	wire, _ := json.Marshal(p1)
	if !strings.Contains(string(wire), fmt.Sprintf(`"sync":%d,"seq":2`, p0.Sync)) {
		t.Fatalf("delta wire names its sync and seq: %s", wire)
	}
	tr.add(&Message{Kind: "user", Text: "q2"})
	if p2 := ms.patch(tr); p2 == nil || p2.Pos != nil || p2.Sync != p0.Sync || p2.Seq != 3 {
		t.Fatalf("message patch follows seq 2: %+v", p2)
	} else if wire, _ := json.Marshal(p2); !strings.Contains(string(wire), fmt.Sprintf(`"sync":%d,"seq":3`, p0.Sync)) {
		t.Fatalf("full wire names its sync and seq: %s", wire)
	}

	var other msgSync // the snapshot's, or a new connection's
	if p := other.patch(tr); p == nil || p.Sync == p0.Sync || p.Seq != 1 {
		t.Fatalf("another sync names its own: %+v vs %d", p, p0.Sync)
	}
	ms = msgSync{} // streamChat on another transcript
	if p := ms.patch(tr); p == nil || p.Sync == p0.Sync || p.Seq != 1 {
		t.Fatalf("a reset sync starts a new one: %+v", p)
	}
}
