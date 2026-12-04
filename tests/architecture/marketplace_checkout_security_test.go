package architecture_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func readMarketplaceSource(t *testing.T, parts ...string) string {
	t.Helper()
	path := filepath.Join(append([]string{"..", "..", "ejemplos", "Joss-Red-JosSecurity"}, parts...)...)
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			t.Skipf("skipping external JosSecurity contract: %s is not available", path)
		}
		t.Fatalf("read %s: %v", path, err)
	}
	return string(raw)
}

func TestMarketplaceCheckoutFailsClosedUntilStripeConfirmsPayment(t *testing.T) {
	stripe := readMarketplaceSource(t, "app", "services", "StripeService.joss")
	shop := readMarketplaceSource(t, "app", "controllers", "ShopController.joss")

	for _, forbidden := range []string{
		`"url": $params ["success_url"]`,
		`return redirect("/shop/checkout/success/" . $orderNumber`,
		`return redirect("/shop/checkout/cart-success/" . $orderNumber`,
		`"cs_stripe_"`,
	} {
		if strings.Contains(stripe+shop, forbidden) {
			t.Fatalf("marketplace checkout contains fail-open payment fallback %q", forbidden)
		}
	}

	for _, required := range []string{
		`"form": $body`,
		`reason=missing_secret_key`,
		`metadata[order_number]`,
		`metadata[product_slug]`,
		`metadata[cart_data]`,
	} {
		if !strings.Contains(stripe, required) {
			t.Errorf("Stripe service is missing security contract %q", required)
		}
	}

	for _, required := range []string{
		`reason=missing_or_invalid_session_id`,
		`reason=missing_or_invalid_cart_session_id`,
		`reason=stripe_payload_mismatch`,
		`reason=stripe_cart_payload_mismatch`,
		`reason=receipt_access_denied`,
		`transaction_reference": strval($sessionId)`,
	} {
		if !strings.Contains(shop, required) {
			t.Errorf("Shop controller is missing fail-closed contract %q", required)
		}
	}
}

func TestMarketplaceOperationalFailuresRemainObservable(t *testing.T) {
	shop := readMarketplaceSource(t, "app", "controllers", "ShopController.joss")
	media := readMarketplaceSource(t, "app", "controllers", "BlogController.joss")
	storage := readMarketplaceSource(t, "..", "..", "std", "storage", "storage.joss")

	for label, source := range map[string]string{
		"catalog": shop,
		"media":   media,
		"storage": storage,
	} {
		if !strings.Contains(source, "print(") {
			t.Errorf("%s path has no console diagnostics", label)
		}
	}
	for _, required := range []string{"[Shop Catalog]", "pagination_returned_empty_with_positive_total"} {
		if !strings.Contains(shop, required) {
			t.Errorf("catalog diagnostics missing %q", required)
		}
	}
	for _, required := range []string{"[Media Error]", "not_found_in_local_or_cloud"} {
		if !strings.Contains(media, required) {
			t.Errorf("media diagnostics missing %q", required)
		}
	}
	for _, required := range []string{"[Storage OCI Error]", "incomplete_configuration", "request_signing_failed", "object_request_failed"} {
		if !strings.Contains(storage, required) {
			t.Errorf("storage diagnostics missing %q", required)
		}
	}
}
