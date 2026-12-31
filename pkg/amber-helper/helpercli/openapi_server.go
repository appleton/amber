package helpercli

import (
	"net/http"

	"github.com/appleton/amber/pkg/amber-helper/internal/handler"
	"github.com/appleton/amber/pkg/common/identity"
)

func RunOpenAPIServer() error {
	api := handler.New().OpenAPI()
	addr := identity.Getenv("HELPER_OPENAPI_ADDR")
	if addr == "" {
		addr = ":8080"
	}

	return http.ListenAndServe(addr, api.Adapter())
}
