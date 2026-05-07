package health

import "time"

type Health struct {
	Service   string    `json:"service"`
	Version   string    `json:"version"`
	Status    string    `json:"status"`
	Timestamp time.Time `json:"timestamp"`
}

func HealthController(service, version string) Health {
	return Health{
		Service:   service,
		Version:   version,
		Status:    "ok",
		Timestamp: time.Now().UTC(),
	}
}
