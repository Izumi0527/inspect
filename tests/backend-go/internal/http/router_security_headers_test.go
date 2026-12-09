package http_test

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/labstack/echo/v4"

	"github.com/your-org/inspect-system/backend-go/internal/config"
	apphttp "github.com/your-org/inspect-system/backend-go/internal/http"
)

func TestNewServer_SetsXPermittedCrossDomainPoliciesNoneOnAllResponses(t *testing.T) {
	server := apphttp.NewServer(
		config.Config{
			AppVersion:  "test",
			CorsOrigins: []string{"https://inspect.example.com"},
		},
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
	)

	server.GET("/__test/ok", func(c echo.Context) error {
		return c.NoContent(http.StatusOK)
	})
	server.GET("/__test/download", func(c echo.Context) error {
		c.Response().Header().Set("Content-Disposition", `attachment; filename="report.csv"`)
		return c.String(http.StatusOK, "id,name\n1,test\n")
	})
	server.GET("/__test/panic", func(c echo.Context) error {
		panic("boom")
	})

	cases := []struct {
		name       string
		method     string
		target     string
		headers    map[string]string
		wantStatus int
	}{
		{
			name:       "health check returns 200",
			method:     http.MethodGet,
			target:     "/health",
			wantStatus: http.StatusOK,
		},
		{
			name:       "custom ok route returns 200",
			method:     http.MethodGet,
			target:     "/__test/ok",
			wantStatus: http.StatusOK,
		},
		{
			name:       "attachment download route returns 200",
			method:     http.MethodGet,
			target:     "/__test/download",
			wantStatus: http.StatusOK,
		},
		{
			name:       "crossdomain.xml returns 404",
			method:     http.MethodGet,
			target:     "/crossdomain.xml",
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "POST /health returns 405",
			method:     http.MethodPost,
			target:     "/health",
			wantStatus: http.StatusMethodNotAllowed,
		},
		{
			name:   "CORS preflight OPTIONS returns 204",
			method: http.MethodOptions,
			target: "/__test/ok",
			headers: map[string]string{
				"Origin":                        "https://inspect.example.com",
				"Access-Control-Request-Method": http.MethodGet,
			},
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "panic route returns 500",
			method:     http.MethodGet,
			target:     "/__test/panic",
			wantStatus: http.StatusInternalServerError,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.target, nil)
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}

			rec := httptest.NewRecorder()
			server.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%q)", rec.Code, tc.wantStatus, rec.Body.String())
			}

			gotPolicies := rec.Header().Values("X-Permitted-Cross-Domain-Policies")
			wantPolicies := []string{"none"}
			if !reflect.DeepEqual(gotPolicies, wantPolicies) {
				t.Fatalf("X-Permitted-Cross-Domain-Policies = %#v, want %#v", gotPolicies, wantPolicies)
			}

			gotDownload := rec.Header().Values("X-Download-Options")
			wantDownload := []string{"noopen"}
			if !reflect.DeepEqual(gotDownload, wantDownload) {
				t.Fatalf("X-Download-Options = %#v, want %#v", gotDownload, wantDownload)
			}

			gotCSP := rec.Header().Values("Content-Security-Policy")
			wantCSP := []string{"default-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"}
			if !reflect.DeepEqual(gotCSP, wantCSP) {
				t.Fatalf("Content-Security-Policy = %#v, want %#v", gotCSP, wantCSP)
			}

			if gotServer := rec.Header().Values("Server"); len(gotServer) != 0 {
				t.Fatalf("Server = %#v, want empty", gotServer)
			}
			if gotPoweredBy := rec.Header().Values("X-Powered-By"); len(gotPoweredBy) != 0 {
				t.Fatalf("X-Powered-By = %#v, want empty", gotPoweredBy)
			}
		})
	}
}

func TestNewServer_SetsSecurityHeadersOnPreMiddlewareError(t *testing.T) {
	server := apphttp.NewServer(
		config.Config{
			AppVersion:  "test",
			CorsOrigins: []string{"https://inspect.example.com"},
		},
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
		nil,
	)

	server.Pre(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			return echo.NewHTTPError(http.StatusBadRequest, "bad pre")
		}
	})

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	server.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d (body=%q)", rec.Code, http.StatusBadRequest, rec.Body.String())
	}

	if got, want := rec.Header().Values("X-Permitted-Cross-Domain-Policies"), []string{"none"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("X-Permitted-Cross-Domain-Policies = %#v, want %#v", got, want)
	}
	if got, want := rec.Header().Values("X-Download-Options"), []string{"noopen"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("X-Download-Options = %#v, want %#v", got, want)
	}
	wantCSP := []string{"default-src 'none'; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'self'"}
	if got := rec.Header().Values("Content-Security-Policy"); !reflect.DeepEqual(got, wantCSP) {
		t.Fatalf("Content-Security-Policy = %#v, want %#v", got, wantCSP)
	}
	if gotServer := rec.Header().Values("Server"); len(gotServer) != 0 {
		t.Fatalf("Server = %#v, want empty", gotServer)
	}
	if gotPoweredBy := rec.Header().Values("X-Powered-By"); len(gotPoweredBy) != 0 {
		t.Fatalf("X-Powered-By = %#v, want empty", gotPoweredBy)
	}
}
