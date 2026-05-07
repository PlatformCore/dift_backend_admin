package appconfig

import (
	coreconfig "github.com/yourorg/ride-admin-service/internal/config"
)

type Config = coreconfig.Config

func LoadConfig(configPath string) (*Config, error) {
	return coreconfig.Load(configPath)
}
