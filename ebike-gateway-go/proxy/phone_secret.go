package proxy

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/tidwall/gjson"
)

// Tenant switching: after login, the clients call phoneSecretPath and later hand
// data.secret to /oauth/token with grant_type=phone_secret. The backend derives
// that secret from the phone number in the request and a public salt, so anyone
// could compute it for any phone. The gateway replaces it with an HMAC bound to
// the caller's own pin; ebike-auth-go checks the same HMAC (utils.PhoneSecret).
const phoneSecretPath = "/business/tenant/queryList"

// isPhoneSecretPath also matches what Spring routes to the same handler
// (trailing slashes; case for safety). GuardMiddleware already refuses ";", "//"
// and encoded separators.
func isPhoneSecretPath(p string) bool {
	return strings.EqualFold(strings.TrimRight(p, "/"), phoneSecretPath)
}

// maxPhoneSecretBody bounds the buffered queryList response.
const maxPhoneSecretBody = 8 << 20

var errEncodedResponse = errors.New("encoded tenant list response cannot be rewritten")

// PhoneSecret is the tenant-switch secret of the user with this pin. Keep in
// step with ebike-auth-go utils.PhoneSecret.
func PhoneSecret(key, pin string) string {
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte("ebike-phone-secret:v2:" + pin))
	return "v2" + hex.EncodeToString(m.Sum(nil))
}

// callerPin is the pin of the verified token, set by SecurityMiddleware.
func callerPin(c *gin.Context) string {
	v, ok := c.Get("claims")
	if !ok {
		return ""
	}
	claims, ok := v.(jwt.MapClaims)
	if !ok {
		return ""
	}
	pin, _ := claims["user_name"].(string)
	return pin
}

// phoneSecretProxy forwards the tenant list request and swaps the secret in the
// response for PhoneSecret(key, pin). Without a pin the secret is emptied.
func phoneSecretProxy(remote *url.URL, key, pin string, onError func(http.ResponseWriter, *http.Request, error)) *httputil.ReverseProxy {
	secret := ""
	if pin != "" {
		secret = PhoneSecret(key, pin)
	}
	p := httputil.NewSingleHostReverseProxy(remote)
	p.Transport = gatewayTransport
	p.ErrorHandler = onError
	p.ModifyResponse = func(resp *http.Response) error {
		// The caller drops the client's Accept-Encoding, so the transport asks
		// for gzip and decodes it; anything still encoded is refused.
		if resp.Header.Get("Content-Encoding") != "" {
			resp.Body.Close()
			return errEncodedResponse
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxPhoneSecretBody))
		resp.Body.Close()
		if err != nil {
			return err
		}
		out := replaceSecret(body, secret)
		resp.Body = io.NopCloser(bytes.NewReader(out))
		resp.ContentLength = int64(len(out))
		resp.Header.Set("Content-Length", strconv.Itoa(len(out)))
		return nil
	}
	return p
}

// replaceSecret swaps the raw JSON value at data.secret in place, leaving the
// rest of the document byte for byte (long ids must not pass through float64).
func replaceSecret(body []byte, secret string) []byte {
	v := gjson.GetBytes(body, "data.secret")
	if !v.Exists() || v.Index <= 0 || v.Index+len(v.Raw) > len(body) {
		return body
	}
	quoted, _ := json.Marshal(secret)
	out := make([]byte, 0, len(body)-len(v.Raw)+len(quoted))
	out = append(out, body[:v.Index]...)
	out = append(out, quoted...)
	return append(out, body[v.Index+len(v.Raw):]...)
}
