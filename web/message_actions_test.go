package web

import (
	"testing"

	"github.com/bibibox/calico/internal/nodetest"
)

func TestPluginMessageActions(t *testing.T) {
	t.Parallel()
	if out, err := nodetest.RunFile(t, "", "testdata/message-actions.cjs"); err != nil {
		t.Fatalf("message actions: %v\n%s", err, out)
	}
}
