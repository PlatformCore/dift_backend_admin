package app

import "os"

type Config struct {
	ListenAddr  string
	AdminAddr   string
	AdminAPIKey string
	Workers     int
}

func LoadConfig() Config {
	return Config{
		ListenAddr:  envOr("LISTEN_ADDR", ":8080"),
		AdminAddr:   envOr("ADMIN_ADDR", ":8081"),
		AdminAPIKey: envOr("ADMIN_API_KEY", "dev-secret-key"),
		Workers:     16,
	}
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
