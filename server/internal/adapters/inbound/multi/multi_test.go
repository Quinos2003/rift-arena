package multi

import (
	"context"
	"testing"
	"time"

	"github.com/Quinos2003/rift-arena/server/internal/adapters/inbound/memnet"
)

func TestMergeAcceptsFromEveryTransport(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	a, b := memnet.NewListener(4), memnet.NewListener(4)
	m := Merge(ctx, a, b)
	a.Dial()
	b.Dial()
	for i := 0; i < 2; i++ {
		if _, err := m.Accept(ctx); err != nil {
			t.Fatal(err)
		}
	}
}
