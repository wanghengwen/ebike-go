package middleware

import (
	"bytes"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"ebike-gateway-go/logger"
	"ebike-gateway-go/response"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

// authoritiesHeader carries the verified JWT claims to the Java backends, which
// trust it as the caller's identity. Only SecurityMiddleware may set it.
const authoritiesHeader = "authorities"

// maxGuardBody bounds how much of a JSON or form body is buffered for inspection.
const maxGuardBody = 10 << 20

// tenantIDPattern is what a tenant id may look like: digits in practice, a
// domain name on /business/tenant/authInfo. The Java TenantLineHandler pastes
// the value into SQL unescaped, so quotes, spaces and parentheses must never pass.
var tenantIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{0,64}$`)

// GuardMiddleware runs before routing and rejects requests the backends would
// mishandle: non-canonical paths (Tomcat resolves "/a/..;/b" to "/b" after the
// route matched "/a/**"), forged identity headers and injectable tenant ids.
func GuardMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request.Header.Del(authoritiesHeader)

		if !isCanonicalPath(c.Request.RequestURI) {
			reject(c, "非法请求路径")
			return
		}

		if !tenantIDsValid(c.Request.URL.Query()) || !tenantIDsValid(url.Values(c.Request.Header)) {
			reject(c, "非法租户参数")
			return
		}

		body, ok := readInspectableBody(c)
		if !ok {
			response.Abort(c, http.StatusBadRequest, response.CodeParamException, "读取请求体失败")
			return
		}
		if body != nil && !bodyTenantIDsValid(c.GetHeader("Content-Type"), body) {
			reject(c, "非法租户参数")
			return
		}

		c.Next()
	}
}

func reject(c *gin.Context, msg string) {
	logger.Log.Warn("Request rejected by guard",
		zap.String("reason", msg),
		zap.String("method", c.Request.Method),
		zap.String("uri", c.Request.RequestURI),
		zap.String("clientIP", c.ClientIP()),
	)
	response.Abort(c, http.StatusBadRequest, response.CodeParamException, msg)
}

// isCanonicalPath reports whether the raw request path has a single meaning for
// every server on the way: no path parameters, dot segments, empty segments,
// backslashes or encoded separators.
func isCanonicalPath(requestURI string) bool {
	p, _, _ := strings.Cut(requestURI, "?")
	if !strings.HasPrefix(p, "/") || strings.ContainsAny(p, ";\\") || strings.Contains(p, "//") {
		return false
	}
	lower := strings.ToLower(p)
	for _, enc := range []string{"%2e", "%2f", "%5c", "%3b", "%25", "%00"} {
		if strings.Contains(lower, enc) {
			return false
		}
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// isTenantKey matches the spellings a Java binder maps to "tenantId"
// (fastjson ignores case, '_' and '-').
func isTenantKey(key string) bool {
	k := strings.NewReplacer("_", "", "-", "").Replace(strings.ToLower(key))
	return k == "tenantid"
}

func tenantIDsValid(values url.Values) bool {
	for key, vals := range values {
		if !isTenantKey(key) {
			continue
		}
		for _, v := range vals {
			if !tenantIDPattern.MatchString(v) {
				return false
			}
		}
	}
	return true
}

func bodyTenantIDsValid(contentType string, body []byte) bool {
	ct := strings.ToLower(contentType)
	switch {
	case strings.HasPrefix(ct, "application/x-www-form-urlencoded"):
		form, err := url.ParseQuery(string(body))
		if err != nil {
			return false
		}
		return tenantIDsValid(form)
	case len(bytes.TrimSpace(body)) == 0:
		return true
	default:
		// Spring reads JSON regardless of a missing or odd Content-Type in some
		// paths, so any body that parses as JSON is checked.
		if !gjson.ValidBytes(body) {
			return true
		}
		return jsonTenantIDsValid(gjson.ParseBytes(body))
	}
}

func jsonTenantIDsValid(v gjson.Result) bool {
	valid := true
	switch {
	case v.IsObject():
		v.ForEach(func(key, val gjson.Result) bool {
			if isTenantKey(key.String()) && !val.IsObject() && !val.IsArray() {
				if !tenantIDPattern.MatchString(val.String()) {
					valid = false
					return false
				}
			}
			if !jsonTenantIDsValid(val) {
				valid = false
				return false
			}
			return true
		})
	case v.IsArray():
		v.ForEach(func(_, val gjson.Result) bool {
			valid = jsonTenantIDsValid(val)
			return valid
		})
	}
	return valid
}

// readInspectableBody buffers JSON and form bodies (not multipart uploads),
// stores them as "bodyBytes" for the sign and trace middlewares and restores
// the request body for proxying.
func readInspectableBody(c *gin.Context) ([]byte, bool) {
	if c.Request.Body == nil || c.Request.Method == http.MethodGet || c.Request.Method == http.MethodOptions {
		return nil, true
	}
	if strings.HasPrefix(strings.ToLower(c.GetHeader("Content-Type")), "multipart/") {
		return nil, true
	}
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, maxGuardBody+1))
	if err != nil || len(body) > maxGuardBody {
		return nil, false
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	c.Set("bodyBytes", body)
	return body, true
}
