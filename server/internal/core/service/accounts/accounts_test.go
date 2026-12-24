package accounts

import (
	"bytes"
	"context"
	"errors"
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

type clock struct{}

func (clock) Now() time.Time                       { return time.Unix(100, 0) }
func (clock) NewTicker(time.Duration) ports.Ticker { return nil }

func newSvc() (*Service, *store) {
	st := &store{m: map[string]domain.Account{}}
	return New(st, bytes.NewReader(bytes.Repeat([]byte{0xab, 0x01, 0x7f}, 100)), clock{}), st
}

func TestRegisterThenAuthenticate(t *testing.T) {
	svc, st := newSvc()
	ctx := context.Background()
	a, secret, err := svc.Register(ctx, "kite")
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
	a, secret, _ := svc.Register(ctx, "kite")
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
	svc := New(&store{m: map[string]domain.Account{}}, bytes.NewReader(nil), clock{})
	if _, _, err := svc.Register(context.Background(), "x"); err == nil {
		t.Fatal("register must fail without entropy")
	}
}
