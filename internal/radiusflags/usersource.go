package radiusflags

import (
	"errors"
	"flag"
)

// UserSource says where the test users come from: a CSV file or a PostgreSQL
// radcheck table. File wins over a DSN taken from the environment.
type UserSource struct {
	DSN  string
	File string

	dsnFromFlag bool
}

func (s *UserSource) Register(fs *flag.FlagSet, getenv func(string) string) {
	s.DSN = getenv("SEED_DSN")
	fs.Func("seed-dsn", "PostgreSQL DSN (falls back to $SEED_DSN)", func(v string) error {
		s.DSN, s.dsnFromFlag = v, true
		return nil
	})
	fs.StringVar(&s.File, "users-file", "",
		"CSV file of username,password lines to use instead of a database")
}

func (s *UserSource) Validate() error {
	if s.File != "" && s.dsnFromFlag {
		return errors.New("--users-file and --seed-dsn cannot be used together")
	}
	if s.File == "" && s.DSN == "" {
		return errors.New("no users: set --users-file, --seed-dsn or SEED_DSN")
	}
	return nil
}
