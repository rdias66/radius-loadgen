package pool

import (
	"bufio"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"

	loadgenerr "github.com/rdias66/radius-loadgen/internal/errors"
)

const byteOrderMark = "\ufeff"

// LoadUsersFromFile reads username,password lines from a CSV file, in file
// order. Spaces are kept. A first line "username,password" is a header.
func LoadUsersFromFile(path string) ([]User, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck

	text := bufio.NewReader(f)
	if start, _ := text.Peek(len(byteOrderMark)); string(start) == byteOrderMark {
		_, _ = text.Discard(len(byteOrderMark))
	}
	r := csv.NewReader(text)
	r.FieldsPerRecord = 2

	var users []User
	first := true
	for {
		record, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
		header := first && record[0] == "username" && record[1] == "password"
		first = false
		if header {
			continue
		}
		if record[0] == "" || record[1] == "" {
			line, _ := r.FieldPos(0)
			return nil, fmt.Errorf("read %s: line %d: empty username or password", path, line)
		}
		users = append(users, User{Username: record[0], Password: record[1]})
	}
	if len(users) == 0 {
		return nil, fmt.Errorf("read %s: %w", path, loadgenerr.ErrPoolEmpty)
	}
	return users, nil
}
