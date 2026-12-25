package pool_test

import (
	"context"
	"database/sql/driver"
	"errors"
	"slices"
	"sync"
	"testing"

	loadgenerr "github.com/rdias66/radius-loadgen/internal/errors"
	"github.com/rdias66/radius-loadgen/internal/pool"
	"github.com/rdias66/radius-loadgen/internal/testutil"
)

func TestNewRoundRobinUserPoolRejectsNoUsers(t *testing.T) {
	if _, err := pool.NewRoundRobinUserPool(nil); !errors.Is(err, loadgenerr.ErrPoolEmpty) {
		t.Errorf("error = %v, want ErrPoolEmpty", err)
	}
}

func TestUserPoolCyclesInOrder(t *testing.T) {
	p, err := pool.NewRoundRobinUserPool([]pool.User{{Username: "a"}, {Username: "b"}})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for range 5 {
		got = append(got, p.Next().Username)
	}
	if want := []string{"a", "b", "a", "b", "a"}; !slices.Equal(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
	if p.Len() != 2 {
		t.Errorf("len = %d, want 2", p.Len())
	}
}

func TestUserPoolSharesEvenlyBetweenGoroutines(t *testing.T) {
	p, err := pool.NewRoundRobinUserPool([]pool.User{{Username: "a"}, {Username: "b"}})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	seen := map[string]int{}
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			for range 100 {
				name := p.Next().Username
				mu.Lock()
				seen[name]++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if seen["a"] != 500 || seen["b"] != 500 {
		t.Errorf("calls per user = %v, want 500 each", seen)
	}
}

func TestLoadUsersFromDB(t *testing.T) {
	broken := errors.New("broken")
	tests := []struct {
		name    string
		query   testutil.FakeQuery
		want    []pool.User
		wantErr error
	}{
		{
			name:  "rows",
			query: testutil.FakeQuery{Rows: [][]driver.Value{{"a", "1"}, {"b", "2"}}},
			want:  []pool.User{{Username: "a", Password: "1"}, {Username: "b", Password: "2"}},
		},
		{name: "no rows", wantErr: loadgenerr.ErrPoolEmpty},
		{name: "query fails", query: testutil.FakeQuery{QueryErr: broken}, wantErr: broken},
		{name: "iteration fails", query: testutil.FakeQuery{RowsErr: broken}, wantErr: broken},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.query.Columns = []string{"username", "value"}
			got, err := pool.LoadUsersFromDB(context.Background(), testutil.NewFakeDB(t, &tt.query))
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("error = %v, want %v", err, tt.wantErr)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("users = %v, want %v", got, tt.want)
			}
		})
	}
}
