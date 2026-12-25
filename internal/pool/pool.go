// Package pool manages the subscriber user pool and NAS IP pool cycled
// atomically by worker goroutines during load generation.
package pool

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"sync/atomic"

	loadgenerr "github.com/rdias66/radius-loadgen/internal/errors"
)

// User represents a subscriber credential pair loaded from the PostgreSQL
// radcheck table at startup.
type User struct {
	// Username is the PPPoE login name stored in radcheck.username.
	Username string
	// Password is the cleartext password stored in radcheck with
	// Attribute = "Cleartext-Password".
	Password string
}

// UserPool is a thread-safe cycling store of subscriber credentials.
// Workers call Next in a tight loop; implementations MUST use atomic
// operations, not a mutex, on the hot path.
type UserPool interface {
	// Next returns the next User in round-robin order. It is safe to call
	// from multiple goroutines concurrently.
	Next() User
	// Len returns the total number of users in the pool.
	Len() int
}

// NASPool is a thread-safe cycling store of NAS IP addresses.
//
// Cycling NAS-IP-Address values across requests simulates many NAS devices.
// It does not change HAProxy routing: "balance source" hashes the UDP source
// address, which is always the loadgen host.
//
// Implementations MUST use atomic operations on the hot path.
type NASPool interface {
	// Next returns the next NAS IP address in round-robin order. It is safe
	// to call from multiple goroutines concurrently.
	Next() net.IP
	// Len returns the number of NAS IPs in the pool.
	Len() int
}

// RoundRobinUserPool is a thread-safe round-robin cycling store of subscriber
// credentials. Create with NewRoundRobinUserPool.
type RoundRobinUserPool struct {
	users   []User
	counter atomic.Uint64
}

// NewRoundRobinUserPool returns a RoundRobinUserPool populated with users.
// Returns ErrPoolEmpty if users is empty.
func NewRoundRobinUserPool(users []User) (*RoundRobinUserPool, error) {
	if len(users) == 0 {
		return nil, loadgenerr.ErrPoolEmpty
	}
	return &RoundRobinUserPool{users: users}, nil
}

// Next returns the next User in round-robin order. User is returned by value
// (struct copy); callers may not modify pool internals.
func (p *RoundRobinUserPool) Next() User {
	idx := p.counter.Add(1) - 1
	return p.users[idx%uint64(len(p.users))]
}

// Len returns the total number of users in the pool.
func (p *RoundRobinUserPool) Len() int {
	return len(p.users)
}

// LoadUsersFromDB queries the radcheck table and returns all users that have a
// Cleartext-Password attribute. The returned slice is ordered by username.
// Returns ErrPoolEmpty if the table contains no matching rows.
func LoadUsersFromDB(ctx context.Context, db *sql.DB) ([]User, error) {
	const q = `
		SELECT username, value
		FROM radcheck
		WHERE attribute = 'Cleartext-Password'
		ORDER BY username`

	rows, err := db.QueryContext(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("query radcheck: %w", err)
	}
	defer rows.Close() //nolint:errcheck

	var users []User
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.Username, &u.Password); err != nil {
			return nil, fmt.Errorf("scan user row: %w", err)
		}
		users = append(users, u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate user rows: %w", err)
	}
	if len(users) == 0 {
		return nil, loadgenerr.ErrPoolEmpty
	}
	return users, nil
}
