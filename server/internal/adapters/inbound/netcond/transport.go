package netcond

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/Quinos2003/rift-arena/server/internal/core/ports"
)

// Transport conditions every connection accepted from Inner, pumping each on
// wall time. Use it for manual play-testing under bad networks.
type Transport struct {
	Inner ports.Transport
	Cfg   Config
	n     atomic.Uint64
}

var _ ports.Transport = (*Transport)(nil)

func (t *Transport) Accept(ctx context.Context) (ports.Conn, error) {
	c, err := t.Inner.Accept(ctx)
	if err != nil {
		return nil, err
	}
	cfg := t.Cfg
	cfg.Seed += t.n.Add(1)
	w := Wrap(c, cfg, time.Now())
	go w.Run(ctx, time.Millisecond)
	return w, nil
}
