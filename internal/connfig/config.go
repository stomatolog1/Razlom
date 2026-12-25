package config

import (
	"fmt"
	"os"

	"github.com/joho/godotenv"
)

type Config struct {
	SessionSecret   string
	AcoustIDAppKey  string
	AcoustIDUserKey string
}

func Load() (*Config, error) {
	if err := godotenv.Load(); err != nil {
	}

	cfg := &Config{
		SessionSecret:   os.Getenv("SESSION_SECRET"),
		AcoustIDAppKey:  os.Getenv("ACOUSTID_APP_KEY"),
		AcoustIDUserKey: os.Getenv("ACOUSTID_USER_KEY"),
	}

	if len(cfg.SessionSecret) < 32 {
		return nil, fmt.Errorf("SESSION_SECRET must be at least 32 bytes")
	}

	return cfg, nil
}
