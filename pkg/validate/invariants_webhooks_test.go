package validate

import "testing"

func TestInvariantsWebhooks(t *testing.T) {
	hook := func(h string) map[string]string {
		return tree(map[string]string{"webhooks/w.yaml": "secretName: S\ndeliveryIdHeader: " + h + "\n"})
	}
	runInvCases(t, []invCase{
		{name: "idempotency key", files: hook("Idempotency-Key"), want: []string{}},
		{name: "github delivery", files: hook("X-GitHub-Delivery"), want: []string{}},
		{name: "authorization", files: hook("authorization"), want: []string{"webhook.delivery-header-credential webhooks/w.yaml:2"}},
		{name: "cookie", files: hook("Cookie"), want: []string{"webhook.delivery-header-credential webhooks/w.yaml:2"}},
		{name: "set-cookie", files: hook("Set-Cookie"), want: []string{"webhook.delivery-header-credential webhooks/w.yaml:2"}},
		{name: "leading space", files: hook(`" X-Id"`), want: []string{"webhook.delivery-header-invalid webhooks/w.yaml:2"}},
		{name: "colon", files: hook(`"X:Id"`), want: []string{"webhook.delivery-header-invalid webhooks/w.yaml:2"}},
		{name: "invalid credential-like", files: hook(`"Authorization "`), want: []string{"webhook.delivery-header-invalid webhooks/w.yaml:2"}},
	})
}
