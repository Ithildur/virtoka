package hostid

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
)

type handler struct {
	*httpresource.Access
	*httpresource.HostViews
	*httpboundary.Responder
	enrollment httpresource.HostEnroller
	hosts      httpresource.HostRefresher
	meterAudit httpresource.MeterAuditor
	management *control.ManagementService
}

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	Access     *httpresource.Access
	HostViews  *httpresource.HostViews
	Responder  *httpboundary.Responder
	Enrollment httpresource.HostEnroller
	Hosts      httpresource.HostRefresher
	MeterAudit httpresource.MeterAuditor
	Management *control.ManagementService
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint()
	h := &handler{
		enrollment: deps.Enrollment,
		hosts:      deps.Hosts,
		meterAudit: deps.MeterAudit,
		management: deps.Management,
		Access:     deps.Access,
		HostViews:  deps.HostViews,
		Responder:  deps.Responder,
	}
	changeAvailabilityZoneRoute(r, h)
	changeHostEndpointRoute(r, h)
	changeHostEnrollmentRoute(r, h)
	probeHostKeyRoute(r, h)
	confirmHostKeyRoute(r, h)
	enrollHostRoute(r, h)
	startNodePairingRoute(r, h)
	getNodePairingRoute(r, h)
	cancelNodePairingRoute(r, h)
	downloadManualPackageRoute(r, h)
	repairHostControlIdentityRoute(r, h)
	rotateHostIdentityRoute(r, h)
	setHostMaintenanceRoute(r, h)
	removeHostRoute(r, h)
	renameHostRoute(r, h)
	changeHostEnabledRoute(r, h)
	getHostRoute(r, h)
	getHostHealthRoute(r, h)
	getHostVirtualizationRoute(r, h)
	listHostInventoryRoute(r, h)
	listHostResourceOptionsRoute(r, h)
	listHostNetworkInterfacesRoute(r, h)
	networkConfigurationRoutes(r, h)
	listHostNetworkMappingsRoute(r, h)
	getHostMeterStatusRoute(r, h)
	resolveMeterAuditRoute(r, h)
	listHostMeterHistoryRoute(r, h)
	getHostRemovalBlockersRoute(r, h)
	updateHostCapacityPolicyRoute(r, h)
	updateHostKSMPolicyRoute(r, h)
	updateHostVirtualizationDefaultsRoute(r, h)
	updateHostSettingsRoute(r, h)
	updateHostTrafficPolicyRoute(r, h)
	getHostDefaultStateRoute(r, h)
	publishHostDefaultRoute(r, h)
	refreshHostRoute(r, h)
	getHostMetricsRoute(r, h)
	probeStorageLocationRoute(r, h)
	return r
}
