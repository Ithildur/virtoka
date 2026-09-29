package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Ithildur/EiluneKit/http/routes"

	healthroutes "github.com/Ithildur/virtoka/internal/panel/api/health"
	remoteconsoleroutes "github.com/Ithildur/virtoka/internal/panel/api/remote_console"
	v1routes "github.com/Ithildur/virtoka/internal/panel/api/v1"
	"github.com/Ithildur/virtoka/internal/panel/api/vf"
	platformauth "github.com/Ithildur/virtoka/internal/panel/auth"
	"github.com/Ithildur/virtoka/internal/panel/consolestate"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/imagecatalog"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
	"github.com/Ithildur/virtoka/internal/panel/update"
)

// Handler returns the fully wrapped API handler.
func (server *Server) Handler() http.Handler {
	return server.handler
}

func canonicalOrigin(raw string) (string, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" ||
		parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("browser origin must be an exact HTTPS origin without path")
	}
	return parsed.Scheme + "://" + parsed.Host, nil
}

// Dependencies are application-owned capabilities injected by the composition root.
// PanelUpdates is an optional installed capability.
type Dependencies struct {
	Store          *store.Platform
	Auth           *platformauth.Service
	Servers        *control.ServerService
	Configurations *control.ConfigurationService
	Importer       *control.ImportService
	Operations     *control.OperationService
	Management     *control.ManagementService
	Notifications  *control.NotificationService
	Console        *control.ConsoleService
	Hosts          httpresource.HostRefresher
	MeterAudit     httpresource.MeterAuditor
	Enrollment     httpresource.HostEnroller
	Connections    httpresource.HostConnections
	PanelUpdates   *update.Controller
	ImageCatalog   *imagecatalog.Worker
}

// Options fixes the browser trust boundary. Origin is always the externally
// visible HTTPS origin. TrustedProxies is non-empty only when the HTTP listener
// is loopback behind a TLS-terminating proxy.
type Options struct {
	Origin            string
	TrustedProxies    []netip.Prefix
	CredentialKeyPath string
	MaxBodyBytes      int64
	// Ready is the shared readiness check for health probes and business writes.
	Ready func(context.Context) error
}

// Server owns the HTTP security boundary and request identity sequence.
type Server struct {
	credentialKeyPath string
	httpboundary.Cookies
	httpboundary.Responder
	auth *platformauth.Service

	hsts bool

	maxBody         int64
	handler         http.Handler
	origin          string
	originHost      string
	readyCheck      func(context.Context) error
	requestPrefix   string
	requestSequence atomic.Uint64
	routes          []routes.Route

	trustedProxies []netip.Prefix
}

// New constructs the Provider-neutral API and rejects an ambiguous browser
// origin or insecure non-loopback session configuration.
func New(logger *slog.Logger, dependencies Dependencies, options Options) (*Server, error) {
	if logger == nil || dependencies.Store == nil || dependencies.Auth == nil || dependencies.Servers == nil ||
		dependencies.Configurations == nil || dependencies.Importer == nil || dependencies.Operations == nil ||
		dependencies.Management == nil || dependencies.Notifications == nil || dependencies.Console == nil ||
		dependencies.Hosts == nil || dependencies.MeterAudit == nil || dependencies.Enrollment == nil || dependencies.Connections == nil {
		return nil, fmt.Errorf("platform HTTP dependencies are required")
	}
	if options.Ready == nil {
		return nil, fmt.Errorf("platform HTTP readiness check is required")
	}
	origin, err := canonicalOrigin(options.Origin)
	if err != nil {
		return nil, err
	}
	parsedOrigin, _ := url.Parse(origin)
	for _, prefix := range options.TrustedProxies {
		if !prefix.IsValid() || prefix != prefix.Masked() {
			return nil, fmt.Errorf("trusted proxy prefixes must be valid and canonical")
		}
	}
	if options.MaxBodyBytes == 0 {
		options.MaxBodyBytes = 64 << 10
	}
	if options.MaxBodyBytes < 1024 || options.MaxBodyBytes > 1<<20 {
		return nil, fmt.Errorf("HTTP JSON body limit must be between 1 KiB and 1 MiB")
	}
	var requestPrefix [16]byte
	if _, err := rand.Read(requestPrefix[:]); err != nil {
		return nil, fmt.Errorf("generate HTTP request identity prefix: %w", err)
	}
	cookies := httpboundary.Cookies{Secure: true, SessionCookie: httpboundary.SessionCookie, CSRFCookie: httpboundary.CSRFCookie}
	server := &Server{
		credentialKeyPath: options.CredentialKeyPath,
		auth:              dependencies.Auth,
		hsts:              true,
		maxBody:           options.MaxBodyBytes,
		origin:            origin,
		originHost:        parsedOrigin.Host,
		readyCheck:        options.Ready,
		requestPrefix:     hex.EncodeToString(requestPrefix[:]),
		trustedProxies:    slices.Clone(options.TrustedProxies),
		Cookies:           cookies,
		Logger:            logger,
		Store:             dependencies.Store,
	}
	if err := server.mount(dependencies); err != nil {
		return nil, err
	}
	return server, nil
}

func (server *Server) mount(dependencies Dependencies) error {
	r := routes.NewBlueprint()
	server.register(r, dependencies)
	server.routes = r.Routes()
	describe(server.routes)
	handler, err := server.buildHandler(server.routes)
	if err != nil {
		return fmt.Errorf("build API routes: %w", err)
	}
	server.handler = handler
	return nil
}

// Contracts declares API metadata without starting services or opening a database.
func Contracts() []routes.Route {
	r := routes.NewBlueprint()
	server := &Server{}
	server.register(r, Dependencies{})
	list := r.Routes()
	describe(list)
	return list
}

func describe(list []routes.Route) {
	for i := range list {
		if strings.HasPrefix(list[i].Path, vf.Prefix+"/") {
			vf.Describe(&list[i])
		}
	}
	routing.Describe(list)
}

func (server *Server) register(r *routes.Blueprint, dependencies Dependencies) {
	r.Include(vf.Prefix, vf.Routes(dependencies.Store, dependencies.Management, dependencies.Servers, dependencies.Configurations, dependencies.Auth, server.Cookies))
	responder := &server.Responder
	tickets := consolestate.NewRegistry()
	consoleLimiter := httpboundary.NewLimiter(30, time.Minute, 4096)
	access := &httpresource.Access{Store: responder.Store}
	hostViews := &httpresource.HostViews{Connections: dependencies.Connections}
	preferences := &httpresource.MailPreferences{Responder: responder, Notifications: dependencies.Notifications}
	r.Include("/api/v1/remote-console", remoteconsoleroutes.Routes(remoteconsoleroutes.Dependencies{
		Responder: responder, Console: dependencies.Console, Tickets: tickets, Limiter: consoleLimiter,
	}))
	r.Include("/health", healthroutes.Routes(healthroutes.Dependencies{
		Responder:  responder,
		ReadyCheck: server.readyCheck,
	}))
	r.Include("/api/v1", v1routes.Routes(v1routes.Dependencies{
		Access:            access,
		Cookies:           server.Cookies,
		HostViews:         hostViews,
		MailPreferences:   preferences,
		Responder:         responder,
		Auth:              dependencies.Auth,
		Configurations:    dependencies.Configurations,
		Console:           dependencies.Console,
		ConsoleLimiter:    consoleLimiter,
		ConsoleTickets:    tickets,
		CredentialKeyPath: server.credentialKeyPath,
		Enrollment:        dependencies.Enrollment,
		Hosts:             dependencies.Hosts,
		MeterAudit:        dependencies.MeterAudit,
		ImageCatalog:      dependencies.ImageCatalog,
		Importer:          dependencies.Importer,
		Management:        dependencies.Management,
		Notifications:     dependencies.Notifications,
		Operations:        dependencies.Operations,
		Origin:            server.origin,
		PanelUpdates:      dependencies.PanelUpdates,
		ReadyCheck:        server.readyCheck,
		Servers:           dependencies.Servers,
	}))
}
