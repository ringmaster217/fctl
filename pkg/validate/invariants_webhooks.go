package validate

import (
	"fmt"
	"strings"

	"github.com/ringmaster217/fctl/pkg/diag"
)

// headerTokenPunct is the punctuation RFC 9110 allows in a header name. It
// contains a backtick, so it must stay an interpreted string literal.
const headerTokenPunct = "!#$%&'*+-.^_`|~"

// isHeaderToken reports whether s is a valid HTTP header name (an RFC 9110 token).
func isHeaderToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		b := s[i]
		switch {
		case b >= 'A' && b <= 'Z', b >= 'a' && b <= 'z', b >= '0' && b <= '9':
		case strings.IndexByte(headerTokenPunct, b) >= 0:
		default:
			return false
		}
	}
	return true
}

// credentialHeaders are header names (lower case) that carry credentials.
var credentialHeaders = []string{"authorization", "proxy-authorization", "cookie", "set-cookie", "x-api-key", "x-auth-token"}

// checkDeliveryIDHeaderName reports a deliveryIdHeader that is not a header name.
func checkDeliveryIDHeaderName(env *checkEnv, c *diag.Collector) {
	for _, w := range env.f.Webhooks() {
		h, ok := w.DeliveryIDHeader.Get()
		if !ok || isHeaderToken(h) {
			continue
		}
		c.Add(diag.Diagnostic{
			Code:    diag.WebhookDeliveryHeaderInvalid,
			Pos:     w.DeliveryIDHeader.Pos(),
			Message: fmt.Sprintf("deliveryIdHeader %q is not a valid HTTP header name", h),
			Hint:    "header names use only letters, digits and !#$%&'*+-.^_`|~, with no spaces or colons",
		})
	}
}

// checkDeliveryIDHeaderCredential reports a deliveryIdHeader that carries credentials.
func checkDeliveryIDHeaderCredential(env *checkEnv, c *diag.Collector) {
	for _, w := range env.f.Webhooks() {
		h, ok := w.DeliveryIDHeader.Get()
		if !ok || !isHeaderToken(h) || !contains(credentialHeaders, strings.ToLower(h)) {
			continue
		}
		c.Add(diag.Diagnostic{
			Code:    diag.WebhookDeliveryHeaderCredential,
			Pos:     w.DeliveryIDHeader.Pos(),
			Message: fmt.Sprintf("deliveryIdHeader %q names a header that carries credentials", h),
			Hint:    "name the header that carries the sender's delivery or idempotency ID, such as X-GitHub-Delivery",
		})
	}
}
