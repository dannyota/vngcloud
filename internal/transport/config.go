package transport

import (
	"log/slog"
	"net/http"
	"time"
)

// Config sets the HTTP transport, token source, retries, and observation hooks.
type Config struct {
	// DecisionRoutes registers the allowed decision routes.
	DecisionRoutes map[DecisionRouteID]DecisionRoute
	// VerifyIdentity verifies decision identities.
	VerifyIdentity IdentityVerifier
	// HTTPClient defaults to a client with a 120-second timeout when nil.
	HTTPClient *http.Client
	// TokenSource supplies tokens for authenticated requests.
	TokenSource TokenSource
	// RetryCount sets the retry limit; negative values select zero.
	RetryCount int
	// RetryInterval defaults to one second when not positive.
	RetryInterval time.Duration
	// UserAgent is sent as the request's User-Agent header when nonempty.
	UserAgent string
	// Capture receives eligible request and response captures when set.
	Capture CaptureFunc

	// Logger, when set, receives one Debug record named "request" per HTTP
	// attempt, with the method, the URL path without its query string, the
	// status (omitted when no response was received), and the duration. A
	// nil Logger logs nothing.
	Logger *slog.Logger
}

// New builds a transport client from its configuration.
func New(cfg Config) *Client {
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 120 * time.Second}
	}
	retryCount := cfg.RetryCount
	if retryCount < 0 {
		retryCount = 0
	}
	retryInterval := cfg.RetryInterval
	if retryInterval <= 0 {
		retryInterval = time.Second
	}
	return &Client{
		decisionRoutes: copyDecisionRoutes(cfg.DecisionRoutes),
		verifyIdentity: cfg.VerifyIdentity,
		httpClient:     httpClient,
		tokenSource:    cfg.TokenSource,
		retryCount:     retryCount,
		retryInterval:  retryInterval,
		userAgent:      cfg.UserAgent,
		capture:        cfg.Capture,
		logger:         cfg.Logger,
	}
}
