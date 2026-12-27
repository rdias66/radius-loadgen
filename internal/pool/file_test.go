package pool_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	loadgenerr "github.com/rdias66/radius-loadgen/internal/errors"
	"github.com/rdias66/radius-loadgen/internal/pool"
)

func writeUsers(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "users.csv")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadUsersFromFile(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    []pool.User
	}{
		{"file order", "b,2\na,1\n", []pool.User{{Username: "b", Password: "2"}, {Username: "a", Password: "1"}}},
		{"no final newline", "a,1", []pool.User{{Username: "a", Password: "1"}}},
		{"header, blank line and CRLF", "username,password\r\n\r\na,1\r\n", []pool.User{{Username: "a", Password: "1"}}},
		{"byte order mark", "\ufeffa,1\n", []pool.User{{Username: "a", Password: "1"}}},
		{"byte order mark before a quoted name", "\ufeff\"a\",1\n", []pool.User{{Username: "a", Password: "1"}}},
		{"comma and quote in a password", "a,\"x,\"\"y\"\n", []pool.User{{Username: "a", Password: `x,"y`}}},
		{"spaces are part of the password", "a, 1 \n", []pool.User{{Username: "a", Password: " 1 "}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := pool.LoadUsersFromFile(writeUsers(t, tt.content))
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("users = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLoadUsersFromFileNamesTheBadLineWithoutThePassword(t *testing.T) {
	for name, content := range map[string]string{
		"one field":      "a,1\nhunter2\n",
		"three fields":   "a,1\nb,hunter2,x\n",
		"empty username": "a,1\n,hunter2\n",
		"empty password": "a,1\nb,\n",
		"stray quote":    "a,1\nb,hunter2\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := pool.LoadUsersFromFile(writeUsers(t, content))
			if err == nil {
				t.Fatal("no error")
			}
			if !strings.Contains(err.Error(), "line 2") || strings.Contains(err.Error(), "hunter2") {
				t.Errorf("error must name line 2 and hide the password: %v", err)
			}
		})
	}
}

func TestLoadUsersFromFileWithoutUsers(t *testing.T) {
	for name, content := range map[string]string{"empty": "", "only a header": "username,password\n"} {
		t.Run(name, func(t *testing.T) {
			if _, err := pool.LoadUsersFromFile(writeUsers(t, content)); !errors.Is(err, loadgenerr.ErrPoolEmpty) {
				t.Errorf("error = %v, want ErrPoolEmpty", err)
			}
		})
	}
	if _, err := pool.LoadUsersFromFile(filepath.Join(t.TempDir(), "missing.csv")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("error = %v, want ErrNotExist", err)
	}
}
