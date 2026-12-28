package accounts

import (
	"bytes"
	"context"
	crand "crypto/rand"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Quinos2003/rift-arena/server/internal/core/domain"
	"github.com/Quinos2003/rift-arena/server/internal/core/ports"
)

type store struct {
	mu sync.Mutex
	m  map[string]domain.Account
}

func (s *store) Create(_ context.Context, a domain.Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[a.ID] = a
	return nil
}
func (s *store) Get(_ context.Context, id string) (domain.Account, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.m[id]
	return a, ok, nil
}
func (s *store) Update(_ context.Context, a domain.Account) error {
	return s.Create(context.Background(), a)
}
func (s *store) Count(context.Context) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.m), nil
}

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.now.IsZero() {
		c.now = time.Unix(100, 0)
	}
	return c.now
}
func (c *clock) NewTicker(time.Duration) ports.Ticker { return nil }
func (c *clock) add(d time.Duration) {
	c.Now()
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func newSvc() (*Service, *store) {
	st := &store{m: map[string]domain.Account{}}
	return New(st, crand.Reader, &clock{}), st
}

func TestRegisterThenAuthenticate(t *testing.T) {
	svc, st := newSvc()
	ctx := context.Background()
	a, secret, err := svc.Register(ctx, "kite", "10.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if !idRe.MatchString(a.ID) || !secretRe.MatchString(secret) {
		t.Fatalf("bad id/secret format %q %q", a.ID, secret)
	}
	stored := st.m[a.ID]
	if bytes.Contains(stored.SecretHash[:], []byte(secret)) || stored.SecretHash != HashSecret(secret) {
		t.Fatal("store must hold only the hash")
	}
	got, err := svc.Authenticate(ctx, a.ID, secret)
	if err != nil || got.ID != a.ID || got.Rating != domain.NewRating() {
		t.Fatalf("auth: %+v %v", got, err)
	}
}

func TestAuthenticateRejects(t *testing.T) {
	svc, _ := newSvc()
	ctx := context.Background()
	a, secret, _ := svc.Register(ctx, "kite", "10.0.0.1")
	wrong := strings.Repeat("0", 64)
	cases := map[string][2]string{
		"wrong secret": {a.ID, wrong},
		"unknown id":   {"a_000000000000000000", secret},
		"malformed id": {"../etc", secret},
		"short secret": {a.ID, secret[:10]},
		"upper hex":    {a.ID, strings.ToUpper(secret)},
	}
	for name, c := range cases {
		if _, err := svc.Authenticate(ctx, c[0], c[1]); !errors.Is(err, ErrBadCredentials) {
			t.Errorf("%s: want ErrBadCredentials, got %v", name, err)
		}
	}
}

func TestEntropyFailureSurfaces(t *testing.T) {
	svc := New(&store{m: map[string]domain.Account{}}, bytes.NewReader(nil), &clock{})
	if _, _, err := svc.Register(context.Background(), "x", "10.0.0.1"); err == nil {
		t.Fatal("register must fail without entropy")
	}
}

func TestRegistrationIsRateLimitedPerAddress(t *testing.T) {
	st := &store{m: map[string]domain.Account{}}
	clk := &clock{}
	svc := New(st, crand.Reader, clk)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, _, err := svc.Register(ctx, "p", "10.0.0.1"); err != nil {
			t.Fatalf("burst registration %d: %v", i, err)
		}
	}
	_, _, err := svc.Register(ctx, "p", "10.0.0.1")
	var rl ErrRateLimited
	if !errors.As(err, &rl) || rl.RetryAfter <= 0 {
		t.Fatalf("4th registration should be rate limited, got %v", err)
	}
	if _, _, err := svc.Register(ctx, "p", "10.0.0.2"); err != nil {
		t.Fatalf("other address must not be limited: %v", err)
	}
	clk.add(DefaultLimits().RegisterRefill)
	if _, _, err := svc.Register(ctx, "p", "10.0.0.1"); err != nil {
		t.Fatalf("refilled after the refill period: %v", err)
	}
}

func TestAccountCap(t *testing.T) {
	st := &store{m: map[string]domain.Account{}}
	svc := New(st, crand.Reader, &clock{})
	l := DefaultLimits()
	l.MaxAccounts = 2
	svc.SetLimits(l)
	ctx := context.Background()
	for i, ip := range []string{"a", "b"} {
		if _, _, err := svc.Register(ctx, "p", ip); err != nil {
			t.Fatalf("register %d: %v", i, err)
		}
	}
	if _, _, err := svc.Register(ctx, "p", "c"); !errors.Is(err, ErrFull) {
		t.Fatalf("want ErrFull, got %v", err)
	}
}

func TestConcurrentRegistrationGivesDistinctAccounts(t *testing.T) {
	st := &store{m: map[string]domain.Account{}}
	svc := New(st, crand.Reader, &clock{})
	var wg sync.WaitGroup
	ids := make([]string, 50)
	secrets := make([]string, 50)
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			a, sec, err := svc.Register(context.Background(), "p", strconv.Itoa(i))
			if err != nil {
				t.Error(err)
				return
			}
			ids[i], secrets[i] = a.ID, sec
		}(i)
	}
	wg.Wait()
	seen := map[string]bool{}
	for i, id := range ids {
		if seen[id] {
			t.Fatalf("duplicate id %s", id)
		}
		seen[id] = true
		if _, err := svc.Authenticate(context.Background(), id, secrets[i]); err != nil {
			t.Fatalf("account %d cannot log in: %v", i, err)
		}
	}
	if n, _ := st.Count(context.Background()); n != 50 {
		t.Fatalf("stored %d accounts", n)
	}
}

func TestLimiterMemoryIsBounded(t *testing.T) {
	svc := New(&store{m: map[string]domain.Account{}}, crand.Reader, &clock{})
	l := DefaultLimits()
	l.MaxTrackedIPs = 10
	svc.SetLimits(l)
	for i := 0; i < 30; i++ {
		_, _, _ = svc.Register(context.Background(), "p", strconv.Itoa(i))
	}
	if len(svc.buckets) > 10 {
		t.Fatalf("tracking %d addresses, cap 10", len(svc.buckets))
	}
}
