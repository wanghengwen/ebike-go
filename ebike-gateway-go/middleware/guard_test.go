package middleware

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ebike-gateway-go/logger"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

type seen struct {
	authorities string
	body        string
}

func guardEngine(got *seen) *gin.Engine {
	logger.Log = zap.NewNop()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(GuardMiddleware())
	r.NoRoute(func(c *gin.Context) {
		got.authorities = c.GetHeader(authoritiesHeader)
		b, _ := io.ReadAll(c.Request.Body)
		got.body = string(b)
		c.Status(http.StatusOK)
	})
	return r
}

func do(r *gin.Engine, method, target, contentType, body string, hdr map[string]string) int {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w.Code
}

func TestGuardStripsForgedAuthorities(t *testing.T) {
	var got seen
	r := guardEngine(&got)
	// base64({"client_id":"1"}) as in the client.yhsmkwx.cn report
	code := do(r, http.MethodGet, "/callback/score", "", "", map[string]string{"authorities": "eyJjbGllbnRfaWQiOiIxIn0="})
	if code != http.StatusOK || got.authorities != "" {
		t.Fatalf("forged authorities must be dropped, code=%d authorities=%q", code, got.authorities)
	}
}

func TestGuardRejectsNonCanonicalPaths(t *testing.T) {
	var got seen
	r := guardEngine(&got)
	bad := []string{
		"/callback/..;/actuator",
		"/callback/..;/client/user/info",
		"/callback/%2e%2e/actuator",
		"/callback/%2E%2E/actuator",
		"/callback/..%2factuator",
		"/callback/x;jsessionid=1",
		"/callback//actuator",
		"/callback/../actuator",
		"/callback/./x",
		"/callback/%252e%252e/actuator",
		"/callback\\..\\actuator",
	}
	for _, p := range bad {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RequestURI = p
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: want 400, got %d", p, w.Code)
		}
	}
	for _, p := range []string{"/business/fence/serviceArea/getAll", "/client/rent/x?a=..;%2f", "/oauth/token", "/ebike_visual/2/business/a-b_c.d"} {
		if code := do(r, http.MethodGet, p, "", "", nil); code != http.StatusOK {
			t.Errorf("%s: want 200, got %d", p, code)
		}
	}
}

func TestGuardTenantID(t *testing.T) {
	var got seen
	r := guardEngine(&got)
	inj := `2' AND extractvalue(1,concat(0x7e,(version()),0x7e))-- -`
	union := `1' or 1=2 UNION SELECT NULL,NULL,NULL,(SELECT database()),NULL-- -`
	bad := []struct{ name, method, target, ct, body string }{
		{"json", http.MethodPost, "/business/fence/serviceArea/getAll", "application/json", `{"tenantId":"` + strings.ReplaceAll(inj, `"`, `\"`) + `","platform":"pc"}`},
		{"json union", http.MethodPost, "/business/fence/serviceArea/getAll", "application/json", `{"tenantId":"` + union + `","type":"1"}`},
		{"json case", http.MethodPost, "/x", "application/json", `{"TENANT_ID":"1'"}`},
		{"json nested", http.MethodPost, "/x", "application/json", `{"commandContext":{"tenantId":"1' or '1'='1"}}`},
		{"json array", http.MethodPost, "/x", "application/json", `{"list":[{"tenantId":"1 or 1"}]}`},
		{"json no content-type", http.MethodPost, "/x", "", `{"tenantId":"1'"}`},
		{"form", http.MethodPost, "/x", "application/x-www-form-urlencoded", "tenantId=1%27+or+1%3D1&a=b"},
		{"query", http.MethodGet, "/x?tenantId=1%27", "", ""},
		{"query dash", http.MethodGet, "/x?tenant-id=1)", "", ""},
	}
	for _, tc := range bad {
		if code := do(r, tc.method, tc.target, tc.ct, tc.body, nil); code != http.StatusBadRequest {
			t.Errorf("%s: want 400, got %d", tc.name, code)
		}
	}
	if code := do(r, http.MethodGet, "/x", "", "", map[string]string{"tenantId": "1'"}); code != http.StatusBadRequest {
		t.Errorf("header: want 400, got %d", code)
	}

	good := []struct{ name, ct, body string }{
		{"numeric", "application/json", `{"tenantId":"2","type":"1","traceId":"1","platform":"pc"}`},
		{"number literal", "application/json", `{"tenantId":2}`},
		{"domain", "application/json", `{"domain":"weboss.yhsmkwx.cn","tenantId":"weboss.yhsmkwx.cn"}`},
		{"empty", "application/json", `{"tenantId":""}`},
		{"other fields free", "application/json", `{"tenantId":"2","name":"O'Brien (test)"}`},
		{"form", "application/x-www-form-urlencoded", "tenantId=2&name=a%27b"},
		{"xml callback", "text/xml", `<xml><tenantId>1'</tenantId></xml>`},
	}
	for _, tc := range good {
		code := do(r, http.MethodPost, "/x", tc.ct, tc.body, nil)
		if code != http.StatusOK {
			t.Errorf("%s: want 200, got %d", tc.name, code)
		}
		if got.body != tc.body {
			t.Errorf("%s: body not forwarded intact: %q", tc.name, got.body)
		}
	}
}

func TestGuardBodyLimit(t *testing.T) {
	var got seen
	r := guardEngine(&got)
	big := `{"a":"` + strings.Repeat("x", maxGuardBody) + `"}`
	if code := do(r, http.MethodPost, "/x", "application/json", big, nil); code != http.StatusBadRequest {
		t.Fatalf("oversized body: want 400, got %d", code)
	}
}
