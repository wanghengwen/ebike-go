package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"ebike-auth-go/internal/pkg/config"
	"ebike-auth-go/internal/pkg/redis"
	"ebike-auth-go/internal/pkg/utils"
)

func TestHTTPHealthEndpoint(t *testing.T) {
	env := setupIntegrationEnv(t, "business")
	req := httptest.NewRequest(http.MethodGet, "/actuator/health", nil)
	w := httptest.NewRecorder()
	env.router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("health status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestHTTPBusinessTokenUnauthorized(t *testing.T) {
	env := setupIntegrationEnv(t, "business")
	_, result := postOAuthToken(t, env.router, "", "", map[string]interface{}{
		"grant_type": "password",
		"traceId":    testTraceID,
		"tenantId":   testTenantID,
	}, nil)
	if result.Success || result.Code != CodeAccessUnauthorized {
		t.Fatalf("expected %s, got %+v", CodeAccessUnauthorized, result)
	}
}

func TestHTTPBusinessTokenInvalidGrant(t *testing.T) {
	env := setupIntegrationEnv(t, "business")
	_, result := postOAuthToken(t, env.router, testTenantID, testClientPass, map[string]interface{}{
		"grant_type": "unknown_grant",
		"traceId":    testTraceID,
		"tenantId":   testTenantID,
	}, nil)
	if result.Success || result.Code != CodeInvalidGrant {
		t.Fatalf("expected %s, got %+v", CodeInvalidGrant, result)
	}
}

func TestHTTPBusinessTokenAKSuccess(t *testing.T) {
	env := setupIntegrationEnv(t, "business")
	_, result := postOAuthToken(t, env.router, testTenantID, testClientPass, map[string]interface{}{
		"grant_type": "ak",
		"key":        "service-key",
		"secret":     "service-secret",
		"traceId":    testTraceID,
		"tenantId":   testTenantID,
		"platform":   testPlatform,
		"deviceId":   testDeviceID,
	}, nil)
	if !result.Success || result.Code != CodeSuccess {
		t.Fatalf("expected success, got %+v", result)
	}
	var token TokenCo
	if err := json.Unmarshal(result.Data, &token); err != nil {
		t.Fatalf("decode token: %v", err)
	}
	if token.AccessToken == "" || token.Pin != "service-key" {
		t.Fatalf("unexpected token payload: %+v", token)
	}
}

func TestHTTPBusinessTokenPasswordSuccess(t *testing.T) {
	env := setupIntegrationEnv(t, "business")
	_, result := postOAuthToken(t, env.router, testTenantID, testClientPass, map[string]interface{}{
		"grant_type": "password",
		"username":   "admin001",
		"password":   "password",
		"traceId":    testTraceID,
		"tenantId":   testTenantID,
		"platform":   testPlatform,
		"deviceId":   testDeviceID,
	}, nil)
	if !result.Success {
		t.Fatalf("expected success, got %+v", result)
	}
}

func TestHTTPBusinessTokenPCNoPermission(t *testing.T) {
	env := setupIntegrationEnv(t, "business")
	_, result := postOAuthToken(t, env.router, testTenantID, testClientPass, map[string]interface{}{
		"grant_type": "password",
		"username":   "noperm001",
		"password":   "password",
		"traceId":    testTraceID,
		"tenantId":   testTenantID,
		"platform":   "pc",
		"deviceId":   testDeviceID,
	}, nil)
	if result.Success || result.Code != CodeUserNoPermission {
		t.Fatalf("expected %s, got %+v", CodeUserNoPermission, result)
	}
}

func TestHTTPBusinessPhoneSecret(t *testing.T) {
	env := setupIntegrationEnv(t, "business")
	phone := "+86-13300000001" // pin phone001 in the fake user service
	login := func(secret string) apiResult {
		_, result := postOAuthToken(t, env.router, testTenantID, testClientPass, map[string]interface{}{
			"grant_type": "phone_secret",
			"phone":      phone,
			"secret":     secret,
			"traceId":    testTraceID,
			"tenantId":   testTenantID,
			"platform":   testPlatform,
			"deviceId":   testDeviceID,
		}, nil)
		return result
	}
	config.AppConfig.PhoneSecretKey = "test-key"
	config.AppConfig.PhoneSecretLegacy = false
	t.Cleanup(func() { config.AppConfig.PhoneSecretKey, config.AppConfig.PhoneSecretLegacy = "", false })

	if r := login(utils.PhoneSecret("test-key", "phone001")); !r.Success {
		t.Fatalf("secret of the user's own pin must pass, got %+v", r)
	}
	for name, secret := range map[string]string{
		"legacy formula":    javaBusinessPhoneSecret(phone),
		"another user's":    utils.PhoneSecret("test-key", "someone-else"),
		"another key":       utils.PhoneSecret("other-key", "phone001"),
		"legacy hash of v2": utils.Sha256(utils.PhoneSecret("test-key", "phone001")),
	} {
		if r := login(secret); r.Success || r.Code != CodeException {
			t.Errorf("%s secret must be refused, got %+v", name, r)
		}
	}

	config.AppConfig.PhoneSecretLegacy = true
	if r := login(javaBusinessPhoneSecret(phone)); !r.Success {
		t.Fatalf("legacy secret must pass while PHONE_SECRET_LEGACY is on, got %+v", r)
	}

	config.AppConfig.PhoneSecretKey, config.AppConfig.PhoneSecretLegacy = "", false
	if r := login(utils.PhoneSecret("", "phone001")); r.Success {
		t.Fatalf("without a key no secret may pass, got %+v", r)
	}
}

func TestHTTPBusinessRefreshAndLogout(t *testing.T) {
	env := setupIntegrationEnv(t, "business")
	_, login := postOAuthToken(t, env.router, testTenantID, testClientPass, map[string]interface{}{
		"grant_type": "ak",
		"key":        "service-key",
		"secret":     "service-secret",
		"traceId":    testTraceID,
		"tenantId":   testTenantID,
		"platform":   testPlatform,
		"deviceId":   testDeviceID,
	}, nil)
	if !login.Success {
		t.Fatalf("login failed: %+v", login)
	}
	var token TokenCo
	_ = json.Unmarshal(login.Data, &token)

	_, refresh := postOAuthToken(t, env.router, testTenantID, testClientPass, map[string]interface{}{
		"grant_type":    "refresh_token",
		"refresh_token": token.RefreshToken,
		"traceId":       testTraceID,
		"tenantId":      testTenantID,
		"platform":      testPlatform,
		"deviceId":      testDeviceID,
	}, nil)
	if !refresh.Success {
		t.Fatalf("refresh failed: %+v", refresh)
	}

	authHeader := encodeAuthorities(t, map[string]interface{}{
		"user_name": "service-key",
		"platform":  testPlatform,
	})
	logout := postLogout(t, env.router, authHeader, map[string]interface{}{
		"traceId":  testTraceID,
		"tenantId": testTenantID,
	})
	if !logout.Success || logout.Code != CodeSuccess {
		t.Fatalf("logout failed: %+v", logout)
	}
}

func TestHTTPClientPhoneCode(t *testing.T) {
	env := setupIntegrationEnv(t, "client")
	config.AppConfig.EnablePhoneVerify = true
	t.Cleanup(func() { config.AppConfig.EnablePhoneVerify = false })
	login := func(code, secret string, headers map[string]string) apiResult {
		body := map[string]interface{}{
			"grant_type":  "phone_code",
			"phone":       "+86-13300001111",
			"messageCode": code,
			"traceId":     testTraceID,
			"tenantId":    testTenantID,
			"platform":    testPlatform,
			"deviceId":    testDeviceID,
		}
		if secret != "" {
			body["secret"] = secret
		}
		_, result := postOAuthToken(t, env.router, testTenantID, testClientPass, body, headers)
		return result
	}
	public := map[string]string{PublicEdgeHeader: "public"}

	if r := login(testMessageCode, "", public); !r.Success {
		t.Fatalf("valid SMS code must pass, got %+v", r)
	}
	if r := login("88888888", "", public); r.Success || r.Code != CodeMessageCodeVerifyFailed {
		t.Fatalf("the old debug code must be refused, got %+v", r)
	}
	if r := login("000000", "xyy@2022", public); r.Success {
		t.Fatalf("the fixed secret must be refused through the public ingress, got %+v", r)
	}
	if r := login("000000", "xyy@2022", nil); !r.Success {
		t.Fatalf("partner call with the fixed secret must still pass, got %+v", r)
	}
	if r := login("000000", "other", nil); r.Success {
		t.Fatalf("a wrong secret must be refused, got %+v", r)
	}
}

func TestHTTPClientPhoneSecretJavaFormula(t *testing.T) {
	env := setupIntegrationEnv(t, "client")
	login := func(headers map[string]string) apiResult {
		_, result := postOAuthToken(t, env.router, testTenantID, testClientPass, map[string]interface{}{
			"grant_type": "phone_secret",
			"phone":      javaPhoneSecretPhone,
			"secret":     javaClientPhoneSecret(testTenantID),
			"traceId":    testTraceID,
			"tenantId":   testTenantID,
			"platform":   testPlatform,
			"deviceId":   testDeviceID,
		}, headers)
		return result
	}
	if r := login(nil); !r.Success {
		t.Fatalf("partner call on the private network must pass, got %+v", r)
	}
	if r := login(map[string]string{PublicEdgeHeader: "public"}); r.Success || r.Code != CodeException {
		t.Fatalf("phone_secret through the public ingress must be refused, got %+v", r)
	}
}

func TestHTTPClientAppleExpiredJavaToken(t *testing.T) {
	loadLocalKeys()
	env := setupIntegrationEnv(t, "client")
	_, result := postOAuthToken(t, env.router, testTenantID, testClientPass, map[string]interface{}{
		"grant_type":    "apple",
		"identityToken": javaAppleIdentityToken,
		"fullName":      "Java Test User",
		"traceId":       testTraceID,
		"tenantId":      testTenantID,
		"platform":      testPlatform,
		"deviceId":      testDeviceID,
	}, nil)
	if result.Success || result.Code != CodeSocialLoginFailed {
		t.Fatalf("expected social login failure, got %+v", result)
	}
}

func TestHTTPClientRefreshOtherDeviceLogin(t *testing.T) {
	env := setupIntegrationEnv(t, "client")
	_, login := postOAuthToken(t, env.router, testTenantID, testClientPass, map[string]interface{}{
		"grant_type": "password",
		"username":   "client001",
		"password":   "password",
		"traceId":    testTraceID,
		"tenantId":   testTenantID,
		"platform":   testPlatform,
		"deviceId":   testDeviceID,
	}, nil)
	if !login.Success {
		t.Fatalf("login failed: %+v", login)
	}
	var token TokenCo
	_ = json.Unmarshal(login.Data, &token)

	redisKey := redis.GetLoginDeviceKey(testTenantID, "client001")
	_ = redis.Set(context.Background(), redisKey, "another-device", time.Hour)

	_, refresh := postOAuthToken(t, env.router, testTenantID, testClientPass, map[string]interface{}{
		"grant_type":    "refresh_token",
		"refresh_token": token.RefreshToken,
		"traceId":       testTraceID,
		"tenantId":      testTenantID,
		"platform":      testPlatform,
		"deviceId":      testDeviceID,
	}, nil)
	if refresh.Success || refresh.Code != CodeOtherDeviceLogin {
		t.Fatalf("expected %s, got %+v", CodeOtherDeviceLogin, refresh)
	}
}

func TestHTTPClientPhoneLogout(t *testing.T) {
	env := setupIntegrationEnv(t, "client")
	payload, _ := json.Marshal(map[string]interface{}{
		"tenantId": testTenantID,
		"phone":    "13300000001",
	})
	req := httptest.NewRequest(http.MethodPost, "/oauth/phoneLogout", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	env.router.ServeHTTP(w, req)

	var result apiResult
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !result.Success || result.Code != CodeSuccess {
		t.Fatalf("phoneLogout failed: %+v", result)
	}
}

func TestJavaPhoneSecretHashMatchesGoImplementation(t *testing.T) {
	got := javaClientPhoneSecret("1")
	want := utils.Sha256("+86-13381458187_xyy@2022@1")
	if got != want {
		t.Fatalf("phone secret mismatch: got %s want %s", got, want)
	}
}
