package proxy

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"ebike-gateway-go/logger"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"go.uber.org/zap"
)

// Legacy secret of +86-13388888888: sha256(phone + "_xyy@2022").
const legacyBody = `{"code":"00000","data":{"tenantList":[{"id":241121637250897505,"name":"玉环"}],"secret":"5c2b","x":1},"success":true}`

// phoneSecretVector is HMAC-SHA256("k", "ebike-phone-secret:v2:b_1"); the same
// vector is checked in ebike-auth-go so both sides stay in step.
const phoneSecretVector = "v226d083c79e92e4ed89d6aaa845ffd7058c9b5857d712e461ea89963fa0237719"

func TestPhoneSecretBoundToPin(t *testing.T) {
	if got := PhoneSecret("k", "b_1"); got != phoneSecretVector {
		t.Fatalf("PhoneSecret drifted from ebike-auth-go: %s", got)
	}
	a, b := PhoneSecret("k", "b_1"), PhoneSecret("k", "b_2")
	if a == b || a == PhoneSecret("other", "b_1") || !strings.HasPrefix(a, "v2") || len(a) != 66 {
		t.Fatalf("secrets must depend on key and pin: %s %s", a, b)
	}
}

func TestIsPhoneSecretPath(t *testing.T) {
	for _, p := range []string{phoneSecretPath, phoneSecretPath + "/", phoneSecretPath + "//", "/Business/Tenant/QUERYLIST"} {
		if !isPhoneSecretPath(p) {
			t.Errorf("%s must be rewritten", p)
		}
	}
	for _, p := range []string{"/business/tenant/queryListX", "/business/tenant", "/client/tenant/queryList"} {
		if isPhoneSecretPath(p) {
			t.Errorf("%s must not be rewritten", p)
		}
	}
}

func TestReplaceSecretKeepsDocument(t *testing.T) {
	out := string(replaceSecret([]byte(legacyBody), "v2abc"))
	want := strings.Replace(legacyBody, `"secret":"5c2b"`, `"secret":"v2abc"`, 1)
	if out != want {
		t.Fatalf("got  %s\nwant %s", out, want)
	}
	for _, body := range []string{`{"code":"1","data":null}`, `{"data":{"tenantList":[]}}`, `not json`} {
		if got := string(replaceSecret([]byte(body), "v2abc")); got != body {
			t.Errorf("body without data.secret changed: %s", got)
		}
	}
}

func serveTenantList(t *testing.T, pin, encoding string) (*httptest.ResponseRecorder, http.Header) {
	t.Helper()
	logger.Log = zap.NewNop()
	var seen http.Header
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		if encoding == "gzip" && !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			encoding = ""
		}
		switch encoding {
		case "gzip":
			w.Header().Set("Content-Encoding", "gzip")
			gz := gzip.NewWriter(w)
			_, _ = io.WriteString(gz, legacyBody)
			_ = gz.Close()
		case "":
			_, _ = io.WriteString(w, legacyBody)
		default:
			w.Header().Set("Content-Encoding", encoding)
			_, _ = io.WriteString(w, legacyBody)
		}
	}))
	t.Cleanup(upstream.Close)
	remote, _ := url.Parse(upstream.URL)

	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, phoneSecretPath, strings.NewReader(`{"phone":"+86-13388888888"}`))
	if pin != "" {
		c.Set("claims", jwt.MapClaims{"user_name": pin})
	}
	// No Accept-Encoding, as HandleRequest drops the client's: the transport
	// then asks for gzip itself and decodes the answer.
	phoneSecretProxy(remote, "k", callerPin(c), proxyError).ServeHTTP(w, c.Request)
	return w, seen
}

func TestPhoneSecretProxy(t *testing.T) {
	want := strings.Replace(legacyBody, `"5c2b"`, `"`+PhoneSecret("k", "b_1")+`"`, 1)
	for _, enc := range []string{"", "gzip"} {
		w, seen := serveTenantList(t, "b_1", enc)
		if w.Code != http.StatusOK || w.Body.String() != want {
			t.Fatalf("encoding %q: code=%d body=%s", enc, w.Code, w.Body.String())
		}
		if w.Header().Get("Content-Encoding") != "" || w.Header().Get("Content-Length") != strconv.Itoa(len(want)) {
			t.Errorf("encoding %q: headers %v", enc, w.Header())
		}
		if seen.Get("Accept-Encoding") != "gzip" {
			t.Errorf("transport must negotiate gzip itself, upstream saw %q", seen.Get("Accept-Encoding"))
		}
	}

	w, _ := serveTenantList(t, "", "")
	if !strings.Contains(w.Body.String(), `"secret":""`) {
		t.Errorf("no caller pin must empty the secret: %s", w.Body.String())
	}

	w, _ = serveTenantList(t, "b_1", "br")
	if w.Code != http.StatusBadGateway || strings.Contains(w.Body.String(), "5c2b") {
		t.Errorf("encoded response must fail closed: code=%d body=%s", w.Code, w.Body.String())
	}
}
