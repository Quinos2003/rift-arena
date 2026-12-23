// Package sysclock is the wall-clock implementation of ports.Clock.
package sysclock

import (
	"time"

	"github.com/Quinos2003/rift-arena/server/internal/core/ports"
)

// Clock uses the system time.
type Clock struct{}

var _ ports.Clock = Clock{}

func (Clock) Now() time.Time { return time.Now() }

func (Clock) NewTicker(d time.Duration) ports.Ticker { return ticker{time.NewTicker(d)} }

type ticker struct{ t *time.Ticker }

func (t ticker) C() <-chan time.Time { return t.t.C }
func (t ticker) Stop()               { t.t.Stop() }
