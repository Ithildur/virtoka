package serverid

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	backupsroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/servers/id/backups"
	networkinterfacesroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/servers/id/network_interfaces"
	volumesroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/servers/id/volumes"
	"github.com/Ithildur/virtoka/internal/panel/consolestate"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
)

type handler struct {
	*httpresource.Access
	httpboundary.Cookies
	*httpboundary.Responder
	configurations *control.ConfigurationService
	console        *control.ConsoleService
	consoleLimiter *httpboundary.Limiter
	consoleTickets *consolestate.Registry
	management     *control.ManagementService
	servers        *control.ServerService
	operations     *control.OperationService
}

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	Access         *httpresource.Access
	Cookies        httpboundary.Cookies
	Responder      *httpboundary.Responder
	Configurations *control.ConfigurationService
	Console        *control.ConsoleService
	ConsoleLimiter *httpboundary.Limiter
	ConsoleTickets *consolestate.Registry
	Management     *control.ManagementService
	Servers        *control.ServerService
	Operations     *control.OperationService
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint()
	h := &handler{
		configurations: deps.Configurations,
		console:        deps.Console,
		consoleLimiter: deps.ConsoleLimiter,
		consoleTickets: deps.ConsoleTickets,
		management:     deps.Management,
		servers:        deps.Servers,
		operations:     deps.Operations,
		Access:         deps.Access,
		Cookies:        deps.Cookies,
		Responder:      deps.Responder,
	}
	listServerAuditRoute(r, h)
	listHardwareChangesRoute(r, h)
	discardHardwareChangeRoute(r, h)
	getServerBackupPlanRoute(r, h)
	assignServerBackupPlanRoute(r, h)
	changeNativeConfigTrackingRoute(r, h)
	getNativeConfigStateRoute(r, h)
	getNativeConfigRolloutPlanRoute(r, h)
	rolloutNativeConfigRoute(r, h)
	planNativeNormalizationRoute(r, h)
	getNativeNormalizationPlanRoute(r, h)
	executeNativeNormalizationRoute(r, h)
	getServerConfigurationRoute(r, h)
	getServerAddressesRoute(r, h)
	planServerConfigurationRoute(r, h)
	changeServerConfigurationRoute(r, h)
	createConsoleTicketRoute(r, h)
	createSerialConsoleTicketRoute(r, h)
	getRemoteConsoleRoute(r, h)
	getServerMetricsRoute(r, h)
	finishServerMigrationRoute(r, h)
	resetServerPasswordRoute(r, h)
	revealServerCredentialRoute(r, h)
	rebindServerRoute(r, h)
	submitServerActionRoute(r, h)
	listServerReverseDNSRoute(r, h)
	requestServerReverseDNSRoute(r, h)
	listServerBackupRepositoriesRoute(r, h)
	getServerBackupScheduleRoute(r, h)
	changeServerBackupScheduleRoute(r, h)
	listServerMediaRoute(r, h)
	listServerMediaOptionsRoute(r, h)
	listServerReinstallImagesRoute(r, h)
	listInstallImagesRoute(r, h)
	installPreallocationRoute(r, h)
	cancelPreallocationRoute(r, h)
	listServerSSHKeyOptionsRoute(r, h)
	listServerRescueImagesRoute(r, h)
	mountServerMediaRoute(r, h)
	ejectServerMediaRoute(r, h)
	listServerNetworkOptionsRoute(r, h)
	changeServerDestructiveLockRoute(r, h)
	getPVEGuestLockRoute(r, h)
	unlockPVEGuestRoute(r, h)
	changeServerStateRoute(r, h)
	listServerStorageOptionsRoute(r, h)
	getServerRoute(r, h)
	listServerPlanChangeOptionsRoute(r, h)
	transferServerOwnerRoute(r, h)
	changePlanRoute(r, h)
	r.Include("/backups", backupsroutes.Routes(backupsroutes.Dependencies{
		Access:         deps.Access,
		Responder:      deps.Responder,
		Configurations: deps.Configurations,
		Servers:        deps.Servers,
	}))
	r.Include("/network-interfaces", networkinterfacesroutes.Routes(networkinterfacesroutes.Dependencies{
		Configurations: deps.Configurations,
		Access:         deps.Access,
		Responder:      deps.Responder,
		Servers:        deps.Servers,
	}))
	r.Include("/volumes", volumesroutes.Routes(volumesroutes.Dependencies{
		Access:    deps.Access,
		Responder: deps.Responder,
		Servers:   deps.Servers,
	}))
	return r
}
