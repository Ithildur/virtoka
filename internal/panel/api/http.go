package api

import (
	"context"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/panel/api/vf"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func (server *Server) buildHandler(declarations []routes.Route) (http.Handler, error) {
	mounted := make([]routes.Route, 0, 2*len(declarations))
	headPaths := make(map[string]bool)
	vfAuth := vf.BearerAuth(server.auth)
	for _, route := range declarations {
		if route.Method == http.MethodHead {
			headPaths[route.Path] = true
		}
	}
	for _, declaration := range declarations {
		route := declaration.Clone()
		var boundary []routes.Middleware
		boundary = append(boundary, routeRequest(route))
		switch route.Auth {
		case routes.AuthRequired:
			if strings.HasPrefix(route.Path, vf.Prefix+"/") {
				boundary = append(boundary, vfAuth)
			} else {
				boundary = append(boundary, server.authenticated)
			}
			if routing.RequiresReadiness(route) {
				boundary = append(boundary, server.requireReady)
			}
		case routes.AuthPublic:
		default:
			panic("unsupported Panel authentication policy: " + route.Auth)
		}
		route.Middleware = append(boundary, route.Middleware...)
		mounted = append(mounted, route)
		if route.Method == http.MethodGet && !headPaths[route.Path] {
			head := route.Clone()
			head.Method = http.MethodHead
			mounted = append(mounted, head)
		}
	}
	return routes.NewHandler(mounted, routes.HandlerOptions{
		Middleware: []routes.Middleware{
			server.securityHeaders, server.requestIdentity, server.recoverPanics,
			server.proxyBoundary, server.limitBodies, canonicalRoutePath,
		},
		NotFound:         http.HandlerFunc(server.routeNotFound),
		MethodNotAllowed: http.HandlerFunc(server.routeMethodNotAllowed),
		Unauthorized: http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
			server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorUnauthorized, Message: "authentication required", Status: http.StatusUnauthorized})
		}),
	})
}

type originalURLKey struct{}

// canonicalRoutePath preserves segment boundaries while matching decoded static
// names. Literal percent signs and encoded slashes remain escaped until matching.
func canonicalRoutePath(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		escaped := request.URL.EscapedPath()
		clean := escaped
		if request.Method != http.MethodConnect {
			clean = path.Clean("/" + strings.TrimPrefix(escaped, "/"))
			if strings.HasSuffix(escaped, "/") && clean != "/" {
				clean += "/"
			}
		}
		// The API fallback also owns its directory redirect.
		decoded, _ := url.PathUnescape(clean)
		if decoded == "/api" {
			clean += "/"
		}
		if clean != escaped {
			decoded, _ = url.PathUnescape(clean)
			target := &url.URL{Path: decoded, RawPath: clean, RawQuery: request.URL.RawQuery}
			http.Redirect(w, request, target.String(), http.StatusTemporaryRedirect)
			return
		}
		if request.URL.RawPath == "" {
			next.ServeHTTP(w, request)
			return
		}
		var normalized strings.Builder
		first := true
		for segment := range strings.SplitSeq(escaped, "/") {
			if !first {
				normalized.WriteByte('/')
			}
			first = false
			value, _ := url.PathUnescape(segment)
			value = strings.ReplaceAll(value, "%", "%25")
			value = strings.ReplaceAll(value, "/", "%2F")
			normalized.WriteString(value)
		}
		original := request.URL
		request = request.WithContext(context.WithValue(request.Context(), originalURLKey{}, original))
		request.URL = original.Clone()
		request.URL.RawPath = normalized.String()
		next.ServeHTTP(w, request)
	})
}

func restoreRouteURL(request *http.Request) bool {
	if original, ok := request.Context().Value(originalURLKey{}).(*url.URL); ok {
		request.URL = original
		return true
	}
	return false
}

func routeRequest(route routes.Route) routes.Middleware {
	var names []string
	for _, parameter := range route.Parameters {
		if parameter.In == routes.ParameterPath {
			names = append(names, parameter.Name)
		}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
			httpboundary.RecordRoute(request.Context(), route.Path)
			if restoreRouteURL(request) {
				for _, name := range names {
					value, _ := url.PathUnescape(request.PathValue(name))
					request.SetPathValue(name, value)
				}
			}
			next.ServeHTTP(w, request)
		})
	}
}

func (server *Server) routeNotFound(w http.ResponseWriter, request *http.Request) {
	restoreRouteURL(request)
	if isAPIPath(request.URL) {
		server.NotFoundHandler(w, request)
		return
	}
	http.NotFound(w, request)
}

func (server *Server) routeMethodNotAllowed(w http.ResponseWriter, request *http.Request) {
	restoreRouteURL(request)
	if isAPIPath(request.URL) {
		w.Header().Del("Allow")
		server.NotFoundHandler(w, request)
		return
	}
	if len(w.Header().Values("Allow")) == 0 {
		http.NotFound(w, request)
		return
	}
	w.Header().Set("Allow", strings.Join(w.Header().Values("Allow"), ", "))
	http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
}

func isAPIPath(address *url.URL) bool {
	segment, _, slash := strings.Cut(strings.TrimPrefix(address.EscapedPath(), "/"), "/")
	name, _ := url.PathUnescape(segment)
	return slash && name == "api"
}
