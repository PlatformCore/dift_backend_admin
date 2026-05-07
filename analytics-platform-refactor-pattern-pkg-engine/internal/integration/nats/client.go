package nats

// Client is intentionally small here: analytics-up currently ingests over HTTP.
// Add real NATS connection fields when event-bus ingestion is enabled.
type Client struct{}

func New() *Client { return &Client{} }
