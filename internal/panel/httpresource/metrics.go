package httpresource

import (
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/Ithildur/EiluneKit/http/routes"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
)

// MetricParameters describes the query accepted by MetricQuery.
func MetricParameters() routes.RouteOption {
	return routes.Parameters(
		routes.Parameter{Name: "from", In: routes.ParameterQuery, Required: true, Schema: routes.SchemaOf[time.Time]("")},
		routes.Parameter{Name: "to", In: routes.ParameterQuery, Required: true, Schema: routes.SchemaOf[time.Time]("")},
		routes.Parameter{Name: "resolution", In: routes.ParameterQuery, Required: true, Schema: routes.SchemaOf[domain.MetricResolution]("")},
		routes.Parameter{Name: "max_points", In: routes.ParameterQuery, Description: "Maximum point count, 1–2000; defaults to 1000.", Schema: routes.SchemaOf[int]("")},
	)
}

// MetricQuery validates metric timestamps, resolution and the point limit.
func MetricQuery(request *http.Request) (time.Time, time.Time, domain.MetricResolution, int, error) {
	query := request.URL.Query()
	from, err := time.Parse(time.RFC3339, query.Get("from"))
	if err != nil {
		return time.Time{}, time.Time{}, "", 0, fmt.Errorf("%w: metric from must be RFC3339", control.ErrValidation)
	}
	to, err := time.Parse(time.RFC3339, query.Get("to"))
	if err != nil {
		return time.Time{}, time.Time{}, "", 0, fmt.Errorf("%w: metric to must be RFC3339", control.ErrValidation)
	}
	resolution := domain.MetricResolution(query.Get("resolution"))
	if resolution != domain.MetricResolutionRaw && resolution != domain.MetricResolutionHour && resolution != domain.MetricResolutionDay {
		return time.Time{}, time.Time{}, "", 0, fmt.Errorf("%w: metric resolution is invalid", control.ErrValidation)
	}
	maximum := 1_000
	if raw := query.Get("max_points"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > 2_000 {
			return time.Time{}, time.Time{}, "", 0, fmt.Errorf("%w: max_points must be between 1 and 2000", control.ErrValidation)
		}
		maximum = value
	}
	return from.UTC(), to.UTC(), resolution, maximum, nil
}
