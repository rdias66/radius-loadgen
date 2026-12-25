package radiusflags

import "flag"

func Register(fs *flag.FlagSet, host, secret *string, getenv func(string) string) {
	envOr := func(key, fallback string) string {
		if v := getenv(key); v != "" {
			return v
		}
		return fallback
	}

	fs.StringVar(host, "host", envOr("RADIUS_HOST", "localhost"),
		"RADIUS server hostname or IP address (falls back to $RADIUS_HOST)")

	*secret = envOr("RADIUS_SECRET", "localtesting123")
	fs.Func("secret", "RADIUS shared secret (falls back to $RADIUS_SECRET, then the local dev secret)",
		func(v string) error {
			*secret = v
			return nil
		})
}

func RegisterSeedDSN(fs *flag.FlagSet, name string, dsn *string, getenv func(string) string) {
	*dsn = getenv("SEED_DSN")
	fs.Func(name, "PostgreSQL DSN (falls back to $SEED_DSN)", func(v string) error {
		*dsn = v
		return nil
	})
}
