package collector

// ScrapeTargetDTO is the API-facing representation of a scrape target.
type ScrapeTargetDTO struct {
	Name     string            `json:"name"`
	URL      string            `json:"url"`
	Interval string            `json:"interval"`
	Timeout  string            `json:"timeout"`
	Labels   map[string]string `json:"labels,omitempty"`
}
