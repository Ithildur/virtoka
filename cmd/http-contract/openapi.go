package main

import (
	"bytes"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/EiluneKit/tools/openapi"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
)

func updateOpenAPI(path, manifestPath string, write bool, contracts []routes.Route) error {
	var manifest []string
	for _, route := range contracts {
		policy := "public"
		if route.Auth == routes.AuthRequired {
			policy = "authenticated"
		}
		manifest = append(manifest, policy+" "+route.Method+" "+route.Path)
	}
	slices.Sort(manifest)
	expected, err := os.ReadFile(manifestPath)
	if err != nil {
		return err
	}
	if strings.Join(manifest, "\n")+"\n" != string(expected) {
		return fmt.Errorf("Blueprint paths or authentication differ from %s", manifestPath)
	}
	document, err := openapi.Generate(contracts, openapi.Options{
		Title: "Virtoka API", Version: strconv.FormatUint(httpboundary.CurrentHTTPWireContract().Version, 10),
		Description: "Session cookies and API tokens are alternatives and must not be combined. Cookie writes require the configured HTTPS Origin and matching cookie/header/session CSRF proof. Roles, scopes, ownership, recent authentication and impersonation policies are enforced by the application; see api.md. JSON requests reject null, duplicate and unknown fields and enforce bounded body, depth and collection sizes.",
	})
	if err != nil {
		return err
	}
	document = append(document, '\n')
	if write {
		return writeFile(path, document)
	}
	if current, err := os.ReadFile(path); err != nil || !bytes.Equal(current, document) {
		return fmt.Errorf("%s is stale; run go run ./cmd/http-contract -write", path)
	}
	return nil
}
