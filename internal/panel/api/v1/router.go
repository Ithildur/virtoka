package v1

import (
	"context"

	"github.com/Ithildur/EiluneKit/http/routes"
	authroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/auth"
	availabilityzonesroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/availability_zones"
	backendinventoryroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/backend_inventory"
	backupplanrevisionsroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/backup_plan_revisions"
	backupplansroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/backup_plans"
	backuprepositoriesroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/backup_repositories"
	backupsroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/backups"
	catalogimagebatchesroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/catalog_image_batches"
	catalogimagesroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/catalog_images"
	consoleroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/console"
	dashboardroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/dashboard"
	firewallpoliciesroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/firewall_policies"
	firewallpolicyassignmentsroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/firewall_policy_assignments"
	groupinvitationsroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/group_invitations"
	groupsroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/groups"
	hostbatchesroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/host_batches"
	hostsroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/hosts"
	imagecopybatchesroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/image_copy_batches"
	imagerevisionsroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/image_revisions"
	imagesubscriptions "github.com/Ithildur/virtoka/internal/panel/api/v1/image_subscriptions"
	ipgroupsroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/ip_groups"
	networkpoliciesroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/network_policies"
	networksroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/networks"
	nodepairingroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/node_pairing"
	noticesroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/notices"
	notificationsroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/notifications"
	objectendpointsroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/object_endpoints"
	operationsroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/operations"
	optionsroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/options"
	planrevisionsroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/plan_revisions"
	plansroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/plans"
	provisioningprofilerevisionsroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/provisioning_profile_revisions"
	provisioningprofilesroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/provisioning_profiles"
	queueroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/queue"
	reversednsroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/reverse_dns"
	reversednsprovidersroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/reverse_dns_providers"
	serverbatchesroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/server_batches"
	serverdelegationsroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/server_delegations"
	servernoticesroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/server_notices"
	serversroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/servers"
	storagelocationsroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/storage_locations"
	storagepoolsroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/storage_pools"
	systemroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/system"
	usageroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/usage"
	usersroutes "github.com/Ithildur/virtoka/internal/panel/api/v1/users"
	platformauth "github.com/Ithildur/virtoka/internal/panel/auth"
	"github.com/Ithildur/virtoka/internal/panel/consolestate"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/imagecatalog"
	"github.com/Ithildur/virtoka/internal/panel/update"
)

// Dependencies contains the capabilities used by this route subtree.
type Dependencies struct {
	Access            *httpresource.Access
	Cookies           httpboundary.Cookies
	HostViews         *httpresource.HostViews
	MailPreferences   *httpresource.MailPreferences
	Responder         *httpboundary.Responder
	Auth              *platformauth.Service
	Configurations    *control.ConfigurationService
	Console           *control.ConsoleService
	ConsoleLimiter    *httpboundary.Limiter
	ConsoleTickets    *consolestate.Registry
	CredentialKeyPath string
	Enrollment        httpresource.HostEnroller
	Hosts             httpresource.HostRefresher
	MeterAudit        httpresource.MeterAuditor
	ImageCatalog      *imagecatalog.Worker
	Importer          *control.ImportService
	Management        *control.ManagementService
	Notifications     *control.NotificationService
	Operations        *control.OperationService
	Origin            string
	PanelUpdates      *update.Controller
	ReadyCheck        func(context.Context) error
	Servers           *control.ServerService
}

// Routes declares local endpoints and their immediate resource children.
func Routes(deps Dependencies) *routes.Blueprint {
	r := routes.NewBlueprint(routes.DefaultAuth(routes.AuthRequired))
	r.Include("/auth", authroutes.Routes(authroutes.Dependencies{
		Cookies:         deps.Cookies,
		MailPreferences: deps.MailPreferences,
		Responder:       deps.Responder,
		Auth:            deps.Auth,
		Notifications:   deps.Notifications,
		Origin:          deps.Origin,
	}))
	r.Include("/availability-zones", availabilityzonesroutes.Routes(availabilityzonesroutes.Dependencies{
		Access:     deps.Access,
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	r.Include("/backend-inventory", backendinventoryroutes.Routes(backendinventoryroutes.Dependencies{
		Responder: deps.Responder,
		Importer:  deps.Importer,
	}))
	r.Include("/backup-plan-revisions", backupplanrevisionsroutes.Routes(backupplanrevisionsroutes.Dependencies{
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	r.Include("/backup-plans", backupplansroutes.Routes(backupplansroutes.Dependencies{
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	r.Include("/backup-repositories", backuprepositoriesroutes.Routes(backuprepositoriesroutes.Dependencies{
		Access:     deps.Access,
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	r.Include("/backups", backupsroutes.Routes(backupsroutes.Dependencies{Responder: deps.Responder}))
	r.Include("/catalog-image-batches", catalogimagebatchesroutes.Routes(catalogimagebatchesroutes.Dependencies{
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	r.Include("/catalog-images", catalogimagesroutes.Routes(catalogimagesroutes.Dependencies{
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	r.Include("/console", consoleroutes.Routes(consoleroutes.Dependencies{
		Cookies:        deps.Cookies,
		Responder:      deps.Responder,
		Console:        deps.Console,
		ConsoleLimiter: deps.ConsoleLimiter,
		ConsoleTickets: deps.ConsoleTickets,
		Origin:         deps.Origin,
	}))
	r.Include("/dashboard", dashboardroutes.Routes(dashboardroutes.Dependencies{
		Responder: deps.Responder,
	}))
	r.Include("/firewall-policies", firewallpoliciesroutes.Routes(firewallpoliciesroutes.Dependencies{
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	r.Include("/firewall-policy-assignments", firewallpolicyassignmentsroutes.Routes(firewallpolicyassignmentsroutes.Dependencies{
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	r.Include("/group-invitations", groupinvitationsroutes.Routes(groupinvitationsroutes.Dependencies{
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	r.Include("/groups", groupsroutes.Routes(groupsroutes.Dependencies{
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	r.Include("/host-batches", hostbatchesroutes.Routes(hostbatchesroutes.Dependencies{
		HostViews:  deps.HostViews,
		Responder:  deps.Responder,
		Enrollment: deps.Enrollment,
		Management: deps.Management,
	}))
	r.Include("/hosts", hostsroutes.Routes(hostsroutes.Dependencies{
		Access:     deps.Access,
		HostViews:  deps.HostViews,
		Responder:  deps.Responder,
		Enrollment: deps.Enrollment,
		Hosts:      deps.Hosts,
		MeterAudit: deps.MeterAudit,
		Management: deps.Management,
	}))
	r.Include("/image-subscriptions", imagesubscriptions.Routes(imagesubscriptions.Dependencies{
		Responder:    deps.Responder,
		ImageCatalog: deps.ImageCatalog,
	}))
	r.Include("/image-copy-batches", imagecopybatchesroutes.Routes(imagecopybatchesroutes.Dependencies{
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	r.Include("/image-revisions", imagerevisionsroutes.Routes(imagerevisionsroutes.Dependencies{
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	r.Include("/ip-groups", ipgroupsroutes.Routes(ipgroupsroutes.Dependencies{
		Access:     deps.Access,
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	r.Include("/network-policies", networkpoliciesroutes.Routes(deps.Responder))
	r.Include("/networks", networksroutes.Routes(networksroutes.Dependencies{
		Access:     deps.Access,
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	r.Include("/node-pairing", nodepairingroutes.Routes(nodepairingroutes.Dependencies{
		HostViews:  deps.HostViews,
		Responder:  deps.Responder,
		Enrollment: deps.Enrollment,
		ReadyCheck: deps.ReadyCheck,
	}))
	r.Include("/notices", noticesroutes.Routes(noticesroutes.Dependencies{
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	r.Include("/notifications", notificationsroutes.Routes(notificationsroutes.Dependencies{
		Responder:     deps.Responder,
		Notifications: deps.Notifications,
	}))
	r.Include("/object-endpoints", objectendpointsroutes.Routes(objectendpointsroutes.Dependencies{
		Access:     deps.Access,
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	r.Include("/operations", operationsroutes.Routes(operationsroutes.Dependencies{
		Responder:  deps.Responder,
		Operations: deps.Operations,
	}))
	r.Include("/options", optionsroutes.Routes(optionsroutes.Dependencies{
		Responder: deps.Responder,
	}))
	r.Include("/plan-revisions", planrevisionsroutes.Routes(planrevisionsroutes.Dependencies{
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	r.Include("/plans", plansroutes.Routes(plansroutes.Dependencies{
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	r.Include("/provisioning-profile-revisions", provisioningprofilerevisionsroutes.Routes(provisioningprofilerevisionsroutes.Dependencies{
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	r.Include("/provisioning-profiles", provisioningprofilesroutes.Routes(provisioningprofilesroutes.Dependencies{
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	r.Include("/queue", queueroutes.Routes(queueroutes.Dependencies{
		Responder: deps.Responder,
	}))
	r.Include("/reverse-dns", reversednsroutes.Routes(reversednsroutes.Dependencies{
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	r.Include("/reverse-dns-providers", reversednsprovidersroutes.Routes(reversednsprovidersroutes.Dependencies{
		Access:     deps.Access,
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	r.Include("/server-batches", serverbatchesroutes.Routes(serverbatchesroutes.Dependencies{
		Responder: deps.Responder,
		Servers:   deps.Servers,
	}))
	r.Include("/server-delegations", serverdelegationsroutes.Routes(serverdelegationsroutes.Dependencies{
		Responder:  deps.Responder,
		Management: deps.Management,
	}))
	r.Include("/server-notices", servernoticesroutes.Routes(servernoticesroutes.Dependencies{
		Responder: deps.Responder,
	}))
	r.Include("/servers", serversroutes.Routes(serversroutes.Dependencies{
		Operations:     deps.Operations,
		Access:         deps.Access,
		Cookies:        deps.Cookies,
		Responder:      deps.Responder,
		Configurations: deps.Configurations,
		Console:        deps.Console,
		ConsoleLimiter: deps.ConsoleLimiter,
		ConsoleTickets: deps.ConsoleTickets,
		Management:     deps.Management,

		Servers: deps.Servers,
	}))
	r.Include("/storage-locations", storagelocationsroutes.Routes(storagelocationsroutes.Dependencies{
		Access:     deps.Access,
		Responder:  deps.Responder,
		Hosts:      deps.Hosts,
		Management: deps.Management,
	}))
	r.Include("/storage-pools", storagepoolsroutes.Routes(storagepoolsroutes.Dependencies{
		Access:    deps.Access,
		Responder: deps.Responder,
	}))
	r.Include("/system", systemroutes.Routes(systemroutes.Dependencies{
		Responder:         deps.Responder,
		CredentialKeyPath: deps.CredentialKeyPath,
		PanelUpdates:      deps.PanelUpdates,
	}))
	r.Include("/usage", usageroutes.Routes(usageroutes.Dependencies{
		Access:    deps.Access,
		Responder: deps.Responder,
	}))
	r.Include("/users", usersroutes.Routes(usersroutes.Dependencies{
		MailPreferences: deps.MailPreferences,
		Responder:       deps.Responder,
		Management:      deps.Management,
		Notifications:   deps.Notifications,
	}))
	return r
}
