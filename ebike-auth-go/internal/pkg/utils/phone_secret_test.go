package utils

import "testing"

// Same vector as ebike-gateway-go proxy/phone_secret_test.go: the gateway issues
// the secret, this service checks it.
func TestPhoneSecretMatchesGateway(t *testing.T) {
	const want = "v226d083c79e92e4ed89d6aaa845ffd7058c9b5857d712e461ea89963fa0237719"
	if got := PhoneSecret("k", "b_1"); got != want {
		t.Fatalf("PhoneSecret drifted from ebike-gateway-go: %s", got)
	}
}
