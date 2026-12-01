package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"time"

	"danny.vn/vngcloud/internal/endpoints"
	"danny.vn/vngcloud/internal/routes"
	"danny.vn/vngcloud/internal/tokencache"
	"danny.vn/vngcloud/internal/transport"
)

const defaultUserAgent = "danny.vn/vngcloud"

// Client shares authentication, endpoints, and project discovery state.
type Client struct {
	iamUserLogin         bool
	defaultAuthEndpoints bool
	serviceAccountLogin  bool
	region               string
	vnetworkOverride     bool
	endpoints            endpoints.Set
	transport            *transport.Client
	logger               *slog.Logger

	// profileSettings is the resolved profile's config section, set by
	// LoadConfig only; a Client built by NewConfig or a direct option leaves
	// it nil, so ProfileSetting always returns "" for it.
	profileSettings map[string]string

	// cdnAPIKey is the vCDN API key; see CDNAPIKey. It is a pointer so that
	// fmt prints an address, not the key, when it formats a Client whole:
	// fmt cannot call a Format method on an unexported field.
	cdnAPIKey *cdnKey

	// err is set on a Client returned by ClientOf for a zero Config, so every
	// call fails with ErrInvalidConfig instead of a nil-pointer panic.
	err error

	projectMu           transport.Gate
	decisionProject     *decisionProjectEntry
	projectID           string
	configuredProjectID string
	projectUserID       int

	storageTestClock func() time.Time
	projectTestHook  func()
}

// ProfileSetting returns key's value in the resolved profile's config
// section, or "" when there is no such profile (NewConfig) or no such key.
func (c *Client) ProfileSetting(key string) string {
	return c.profileSettings[key]
}

// defaultClientConfig is the clientConfig every option-application starts
// from, whether from NewConfig's opts or LoadConfig's own resolution.
func defaultClientConfig() clientConfig {
	return clientConfig{
		timeout:       120 * time.Second,
		retryCount:    3,
		retryInterval: time.Second,
		userAgent:     defaultUserAgent,
	}
}

func newClient(opts ...Option) (*Client, error) {
	settings := defaultClientConfig()
	for _, opt := range opts {
		opt.apply(&settings)
	}
	if settings.cdnAPIKey != nil && *settings.cdnAPIKey != "" {
		if err := validateCDNAPIKey("WithCDNAPIKey", *settings.cdnAPIKey); err != nil {
			return nil, err
		}
	}
	return buildClient(settings)
}

// buildClient builds a Client from a fully-resolved clientConfig, applying
// no further options. LoadConfig calls this directly after resolving
// region, project ID, and credentials itself from options, environment
// variables, and profile files, so those resolved values are set once, not
// overridden by re-applying the caller's original options afterward.
func buildClient(settings clientConfig) (*Client, error) {
	if !endpoints.ValidRegion(settings.region) {
		return nil, fmt.Errorf("%w: Region must be a lowercase DNS label of at most 63 bytes", ErrInvalidConfig)
	}
	if settings.credentials == nil && settings.staticToken == "" {
		if settings.serviceAccount != nil {
			if err := settings.serviceAccount.validate(); err != nil {
				return nil, err
			}
		} else if err := settings.iamUser.validate(); err != nil {
			return nil, err
		}
	}

	logger := settings.logger
	if logger == nil {
		logger = slog.New(nopHandler{})
	}

	resolvedEndpoints := endpoints.ResolveIAMUser(settings.region, endpoints.Overrides(settings.endpoints))

	httpClient := buildHTTPClient(settings)
	var ts transport.TokenSource
	switch {
	case settings.credentials != nil:
		ts = settings.credentials
	case settings.staticToken != "":
		ts = staticTokenSource{token: newServiceAccountSecret(settings.staticToken)}
	case settings.serviceAccount != nil:
		source := newServiceAccountTokenSource(settings.serviceAccount, settings.timeout, logger, settings.serviceAccountTransport, settings.serviceAccountClock)
		if settings.tokenCacheDir != "" {
			source.cache = tokencache.New(settings.tokenCacheDir, source.now)
			source.cacheKey = tokencache.NewServiceAccountKey(settings.profile, settings.serviceAccount.clientID, serviceAccountTokenURL, string(*settings.serviceAccount.secret))
		}
		ts = source
	default:
		source := &iamTokenSource{auth: settings.iamUser, logger: logger, endpoints: loginEndpoints{
			signin:    resolvedEndpoints.Signin,
			token:     resolvedEndpoints.Token,
			dashboard: resolvedEndpoints.Dashboard,
		}}
		if settings.tokenCacheDir != "" {
			// The cache shares timeNow, the same clock auth.go's Invalidate
			// reads, rather than time.Now directly: a test that fakes the
			// clock to control the 30-second freshness window must control
			// both, or a disk token's ObtainedAt would be judged against real
			// time while its 401 invalidation is judged against fake time.
			source.cache = tokencache.New(settings.tokenCacheDir, func() time.Time { return timeNow() })
			source.cacheKey = tokencache.Key{
				Profile:   settings.profile,
				RootEmail: settings.iamUser.RootEmail,
				Username:  settings.iamUser.Username,
				SigninURL: firstNonEmpty(settings.iamUser.SigninBaseURL, resolvedEndpoints.Signin),
				TokenURL:  firstNonEmpty(settings.iamUser.TokenURL, resolvedEndpoints.Token),
			}
		}
		ts = source
	}
	var capture transport.CaptureFunc
	if settings.capture != nil {
		capture = func(captured transport.Capture) {
			settings.capture(ResponseCapture{
				Operation:  captured.Operation,
				Method:     captured.Method,
				URL:        captured.URL,
				StatusCode: captured.StatusCode,
				Body:       captured.Body,
			})
		}
	}
	decisionTable := decisionRoutes(settings.region)
	if settings.credentials == nil && settings.staticToken == "" && settings.serviceAccount == nil && !defaultAuthEndpoints(settings.iamUser, resolvedEndpoints, settings.region) {
		decisionTable = nil
	}
	if settings.credentials != nil || settings.staticToken != "" || settings.serviceAccount != nil || !defaultAuthEndpoints(settings.iamUser, resolvedEndpoints, settings.region) {
		delete(decisionTable, DecisionClusterGet)
		delete(decisionTable, DecisionClusterDelete)
	}
	tc := transport.New(transport.Config{
		DecisionRoutes: decisionTable,
		VerifyIdentity: verifyDecisionIdentity,
		HTTPClient:     httpClient,
		TokenSource:    ts,
		RetryCount:     settings.retryCount,
		RetryInterval:  settings.retryInterval,
		UserAgent:      settings.userAgent,
		Capture:        capture,
		Logger:         logger,
	})

	c := &Client{
		defaultAuthEndpoints: defaultAuthEndpoints(settings.iamUser, resolvedEndpoints, settings.region),
		serviceAccountLogin:  settings.credentials == nil && settings.staticToken == "" && settings.serviceAccount != nil,
		iamUserLogin:         settings.credentials == nil && settings.staticToken == "" && settings.serviceAccount == nil,
		storageTestClock:     settings.storageTestClock,
		region:               settings.region,
		vnetworkOverride:     settings.endpoints.VNetwork != "",
		projectID:            settings.projectID,
		configuredProjectID:  settings.projectID,
		cdnAPIKey:            settings.cdnAPIKey,
		endpoints:            resolvedEndpoints,
		transport:            tc,
		logger:               logger,
	}
	return c, nil
}

// Authenticate performs the login flow eagerly and caches the token, so
// configuration and credential errors surface before the first API call. A
// token source that yields an empty token fails here with ErrAuth, the same
// sentinel a request made without Authenticate would fail with.
func (c *Client) Authenticate(ctx context.Context) error {
	if c.err != nil {
		return c.err
	}
	return wrapTransportErr(c.transport.EnsureToken(ctx))
}

type staticTokenSource struct{ token *serviceAccountSecret }

// Token returns the static token with a rolling 24-hour expiry window.
// NeedsRefresh will periodically re-invoke this source, which simply
// re-issues the same unchanging token; a static token never truly refreshes.
func (s staticTokenSource) Token(context.Context) (transport.Token, error) {
	return transport.Token{AccessToken: privateSecretValue(s.token), ExpiresAt: time.Now().Add(24 * time.Hour)}, nil
}

// Invalidate is a no-op: a static token is supplied by the caller and the
// SDK never refreshes it.
func (s staticTokenSource) Invalidate(string) {}

// Region returns the configured region.
func (c *Client) Region() string {
	return c.region
}

// ConfiguredProjectID returns the project ID the caller configured, never one
// discovered later.
func (c *Client) ConfiguredProjectID() string { return c.configuredProjectID }

// ProjectID returns the cached project ID without discovery.
func (c *Client) ProjectID() string {
	c.projectMu.Lock()
	defer c.projectMu.Unlock()
	return c.projectID
}

// ProjectIDContext returns the cached project ID without discovery, respecting ctx.
func (c *Client) ProjectIDContext(ctx context.Context) (string, error) {
	if err := c.projectMu.LockContext(ctx); err != nil {
		return "", err
	}
	defer c.projectMu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return c.projectID, nil
}

// ProjectUserID returns the cached project user ID.
func (c *Client) ProjectUserID() int {
	c.projectMu.Lock()
	defer c.projectMu.Unlock()
	return c.projectUserID
}

// RequireProjectID discovers and caches a project ID when needed.
func (c *Client) RequireProjectID(ctx context.Context) (string, error) {
	if c.err != nil {
		return "", c.err
	}
	if err := c.projectMu.LockContext(ctx); err != nil {
		return "", err
	}
	defer c.projectMu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if c.projectID != "" {
		return c.projectID, nil
	}
	if err := c.discoverProjectLocked(ctx); err != nil {
		return "", err
	}
	return c.projectID, nil
}

// RequireProject resolves the configured project and its user ID.
func (c *Client) RequireProject(ctx context.Context) (Project, error) {
	if c.err != nil {
		return Project{}, c.err
	}
	projects, err := c.ListProjects(ctx, nil)
	if err != nil {
		return Project{}, err
	}
	if c.projectTestHook != nil {
		c.projectTestHook()
	}
	if err := c.projectMu.LockContext(ctx); err != nil {
		return Project{}, err
	}
	defer c.projectMu.Unlock()
	if err := ctx.Err(); err != nil {
		return Project{}, err
	}
	if c.projectID != "" {
		for _, project := range projects {
			if project.ID == c.projectID {
				if err := c.cacheProject(ctx, project, false); err != nil {
					return Project{}, err
				}
				return project, nil
			}
		}
		return Project{ID: c.projectID, Region: c.region}, nil
	}
	switch len(projects) {
	case 0:
		return Project{}, fmt.Errorf("%w: %s", ErrProjectNotFound, c.region)
	case 1:
		if err := c.cacheProject(ctx, projects[0], true); err != nil {
			return Project{}, err
		}
		return projects[0], nil
	default:
		return Project{}, fmt.Errorf("%w: %s", ErrProjectAmbiguous, c.region)
	}
}

// Endpoint returns the configured endpoint for a product.
func (c *Client) Endpoint(product routes.Product) string {
	switch product {
	case routes.ProductVServer:
		return c.endpoints.VServer
	case routes.ProductVLB:
		return c.endpoints.VLB
	case routes.ProductVNet:
		return c.endpoints.VNetwork
	case routes.ProductGLB:
		return c.endpoints.GLB
	case routes.ProductDNS:
		return c.endpoints.DNS
	case routes.ProductVCR:
		return c.endpoints.VCR
	case routes.ProductPortal:
		return c.endpoints.Portal
	case routes.ProductBilling:
		return c.endpoints.Billing
	case routes.ProductCDNDocs:
		return c.endpoints.CDNDocs
	case routes.ProductMonitor:
		return c.endpoints.Monitor
	case routes.ProductIAM:
		return c.endpoints.IAM
	case routes.ProductStorage:
		return c.endpoints.Storage
	case routes.ProductVKS:
		return c.endpoints.VKS
	case routes.ProductBackupCenter:
		return c.endpoints.BackupCenter
	case routes.ProductCDN:
		return c.endpoints.CDN
	case routes.ProductVServerBackup:
		return c.endpoints.VServerBackup
	case routes.ProductDatabase:
		return c.endpoints.Database
	case routes.ProductDashboard:
		return c.endpoints.Dashboard
	default:
		return ""
	}
}

// RouteURL builds a URL using the configured endpoints.
func (c *Client) RouteURL(route routes.Route) string {
	return routes.URL(c, route)
}

// DoDecisionJSON returns verified evidence for a decision response.
func (c *Client) DoDecisionJSON(ctx context.Context, req transport.Request, out any) (transport.DecisionEvidence, error) {
	if c.err != nil {
		return transport.DecisionEvidence{}, c.err
	}
	evidence, err := c.transport.DoDecisionJSON(ctx, req, out)
	return evidence, wrapTransportErr(err)
}

// DoJSON sends a request and decodes its JSON response.
func (c *Client) DoJSON(ctx context.Context, req transport.Request, out any) error {
	_, err := c.DoJSONStatus(ctx, req, out)
	return err
}

// DoJSONStatus is DoJSON but also returns the final HTTP status, so a
// service can build an error envelope that names the actual status a 2xx
// response carried.
func (c *Client) DoJSONStatus(ctx context.Context, req transport.Request, out any) (int, error) {
	if c.err != nil {
		return 0, c.err
	}
	status, err := c.transport.DoJSONStatus(ctx, req, out)
	return status, wrapTransportErr(err)
}

// DoRaw sends req and returns the response's status, its Content-Type
// header, and the raw body, without decoding a JSON envelope: for a source
// that is not JSON, such as an HTML page. Unlike DoJSONStatus, a non-2xx
// status is not itself treated as an error; the caller decides what counts
// as success for its own response shape.
func (c *Client) DoRaw(ctx context.Context, req transport.Request) (int, string, []byte, error) {
	if c.err != nil {
		return 0, "", nil, c.err
	}
	status, contentType, body, err := c.transport.DoRaw(ctx, req)
	return status, contentType, body, wrapTransportErr(err)
}

func wrapTransportErr(err error) error {
	if err == nil {
		return nil
	}
	var refusal *transport.DecisionRefusal
	if errors.As(err, &refusal) {
		cause := error(refusal)
		if sentinel := mapStatusError(refusal.StatusCode); sentinel != nil {
			cause = errors.Join(sentinel, refusal)
		}
		return &APIError{Operation: refusal.Operation, StatusCode: refusal.StatusCode, Code: ResolvedCode(refusal.StatusCode, ""), Message: "decision request refused", Retryable: refusal.StatusCode == http.StatusTooManyRequests, Err: cause}
	}
	var terr *transport.APIError
	if !errors.As(err, &terr) {
		return maskTransportSettlement(err)
	}
	apiErr := &APIError{
		Operation:  terr.Operation,
		StatusCode: terr.StatusCode,
		Code:       ResolvedCode(terr.StatusCode, terr.Code),
		Message:    terr.Message,
		Retryable:  terr.Retryable,
		Err:        mapStatusError(terr.StatusCode),
	}
	if errors.Is(terr.Err, transport.ErrDecisionRevoked) {
		apiErr.Err = terr.Err
	}
	if apiErr.Err == nil {
		apiErr.Err = terr.Err
	} else if terr.KeptObservedStatus && terr.Err != nil {
		apiErr.Err = errors.Join(apiErr.Err, terr.Err)
	}
	return maskTransportSettlement(apiErr)
}

func buildHTTPClient(cfg clientConfig) *http.Client {
	if cfg.httpClient != nil {
		return cfg.httpClient
	}
	roundTripper := cfg.transport
	if roundTripper == nil {
		roundTripper = http.DefaultTransport
	}
	return &http.Client{
		Transport: roundTripper,
		Timeout:   cfg.timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			if req.URL.Host != via[0].URL.Host {
				return fmt.Errorf("redirected from %q to %q: API endpoints have moved, update the endpoint configuration", via[0].URL.Host, req.URL.Host)
			}
			if req.URL.Scheme != via[0].URL.Scheme {
				return errors.New("redirect scheme change refused")
			}
			return nil
		},
	}
}

// iamTokenSource adapts an IAMUserAuth to transport.TokenSource. With no
// cache configured it delegates straight to auth's own in-memory caching.
// With a cache configured, it checks memory first, then the disk cache
// (which performs the login itself when needed), and remembers whatever the
// disk cache returns so this process's later calls skip the disk.
type iamTokenSource struct {
	auth      *IAMUserAuth
	endpoints loginEndpoints
	logger    *slog.Logger
	cache     *tokencache.Cache
	cacheKey  tokencache.Key

	mu       sync.Mutex
	rejected *serviceAccountSecret
}

func (s *iamTokenSource) Token(ctx context.Context) (transport.Token, error) {
	if s.cache == nil {
		token, expiresAt, err := s.auth.token(ctx, s.endpoints, s.logger)
		if err != nil {
			return transport.Token{}, err
		}
		return transport.Token{AccessToken: token, ExpiresAt: expiresAt}, nil
	}

	token, expiresAt, ok, err := s.auth.cachedIfFresh(ctx)
	if err != nil {
		return transport.Token{}, err
	}
	if ok {
		return transport.Token{AccessToken: token, ExpiresAt: expiresAt}, nil
	}

	s.mu.Lock()
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return transport.Token{}, err
	}
	rejected := privateSecretValue(s.rejected)
	s.rejected = nil
	s.mu.Unlock()

	cached, err := s.cache.Get(ctx, s.cacheKey, rejected, func(ctx context.Context) (tokencache.Token, error) {
		token, expiresAt, err := s.auth.doLoginWithCache(ctx, s.endpoints, s.logger, s.cache, s.cacheKey)
		if err != nil {
			return tokencache.Token{}, err
		}
		return tokencache.Token{AccessToken: token, ExpiresAt: expiresAt}, nil
	})
	if err != nil {
		// Cache.Get failed before it could act on rejected (a canceled
		// context, a lock it could not acquire in time): put it back so the
		// next call still treats the token as invalidated, instead of
		// silently reusing it because the rejection was lost here.
		if rejected != "" {
			s.mu.Lock()
			s.rejected = newServiceAccountSecret(rejected)
			s.mu.Unlock()
		}
		if errors.Is(err, tokencache.ErrUnavailable) {
			return transport.Token{}, ErrTokenCache
		}
		return transport.Token{}, err
	}
	if err := s.auth.remember(ctx, cached.AccessToken, cached.ExpiresAt, cached.ObtainedAt); err != nil {
		return transport.Token{}, err
	}
	return transport.Token{AccessToken: cached.AccessToken, ExpiresAt: cached.ExpiresAt}, nil
}

// Invalidate clears auth's in-memory token as usual and, when a disk cache
// is configured, remembers sent so the next Token call passes it to
// Cache.Get as the rejected token. It never records an empty string.
func (s *iamTokenSource) Invalidate(sent string) {
	_ = s.InvalidateContext(context.Background(), sent)
}

// InvalidateContext is an internal transport extension, not a credential
// provider requirement. It checks cancellation after shared IAM acquisition.
func (s *iamTokenSource) InvalidateContext(ctx context.Context, sent string) error {
	if err := s.auth.invalidateContext(ctx, sent); err != nil {
		return err
	}
	if s.cache != nil && sent != "" {
		s.mu.Lock()
		defer s.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return err
		}
		s.rejected = newServiceAccountSecret(sent)
	}
	return nil
}

func mapStatusError(status int) error {
	switch status {
	case http.StatusUnauthorized:
		return ErrAuth
	case http.StatusForbidden:
		return ErrPermission
	case http.StatusNotFound:
		return ErrNotFound
	case http.StatusTooManyRequests:
		return ErrRateLimited
	default:
		return nil
	}
}

type nopHandler struct{}

func (nopHandler) Enabled(context.Context, slog.Level) bool  { return false }
func (nopHandler) Handle(context.Context, slog.Record) error { return nil }
func (h nopHandler) WithAttrs([]slog.Attr) slog.Handler      { return h }
func (h nopHandler) WithGroup(string) slog.Handler           { return h }

// VNetworkOverride reports whether the caller supplied the vNetwork endpoint.
func (c *Client) VNetworkOverride() bool { return c.vnetworkOverride }

type transportSettlementCause struct{ cause error }

func (e *transportSettlementCause) Error() string { return e.cause.Error() }
func (e *transportSettlementCause) Is(target error) bool {
	if target == ErrFailed || target == ErrNotSettled {
		return false
	} //nolint:errorlint
	return errors.Is(e.cause, target)
}

type transportSettlementSingle struct {
	*transportSettlementCause
	child error
}

func (e *transportSettlementSingle) Unwrap() error { return e.child }

type transportSettlementMultiple struct {
	*transportSettlementCause
	children []error
}

func (e *transportSettlementMultiple) Unwrap() []error { return e.children }

func maskTransportSettlement(err error) error {
	if err == nil || (!errors.Is(err, ErrFailed) && !errors.Is(err, ErrNotSettled)) {
		return err
	}
	switch cause := err.(type) { //nolint:errorlint
	case *APIError:
		safe := *cause
		safe.Err = maskTransportSettlement(cause.Err)
		return &safe
	case *url.Error:
		safe := *cause
		safe.Err = maskTransportSettlement(cause.Err)
		return &safe
	case interface{ Unwrap() []error }:
		children := cause.Unwrap()
		masked := make([]error, len(children))
		for i, child := range children {
			masked[i] = maskTransportSettlement(child)
		}
		identity := new(transportSettlementCause)
		identity.cause = err
		return &transportSettlementMultiple{transportSettlementCause: identity, children: masked}
	case interface{ Unwrap() error }:
		identity := new(transportSettlementCause)
		identity.cause = err
		return &transportSettlementSingle{transportSettlementCause: identity, child: maskTransportSettlement(cause.Unwrap())}
	default:
		identity := new(transportSettlementCause)
		identity.cause = err
		return identity
	}
}
