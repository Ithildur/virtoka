package hosts

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	hostidroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/hosts/id"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
)

type handler struct {
	*httpresource.Access
	*httpresource.HostViews
	*httpboundary.Responder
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
		management: deps.Management,
		Access:     deps.Access,
		HostViews:  deps.HostViews,
		Responder:  deps.Responder,
	}
	listHostsRoute(r, h)
	createHostRoute(r, h)
	getHostSettingsRoute(r, h)
	r.Include("/{hostID}", hostidroutes.Routes(hostidroutes.Dependencies{
		Access:     deps.Access,
		HostViews:  deps.HostViews,
		Responder:  deps.Responder,
		Enrollment: deps.Enrollment,
		Hosts:      deps.Hosts,
		MeterAudit: deps.MeterAudit,
		Management: deps.Management,
	}))
	return r
}
