// Package multi merges several transports into one, so the lobby can serve
// WebSocket and UDP clients at the same time.
package multi

import (
	"context"

	"github.com/Quinos2003/rift-arena/server/internal/core/ports"
)

type merged struct{ conns chan ports.Conn }

// Merge accepts from every transport until ctx ends.
func Merge(ctx context.Context, ts ...ports.Transport) ports.Transport {
	m := &merged{conns: make(chan ports.Conn)}
	for _, t := range ts {
		go func(t ports.Transport) {
			for {
				c, err := t.Accept(ctx)
				if err != nil {
					return
				}
				select {
				case m.conns <- c:
				case <-ctx.Done():
					_ = c.Close()
					return
				}
			}
		}(t)
	}
	return m
}

func (m *merged) Accept(ctx context.Context) (ports.Conn, error) {
	select {
	case c := <-m.conns:
		return c, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
