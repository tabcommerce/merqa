package reviews

import (
	"errors"
	"testing"

	"tabcommerce.io/api/internal/adminerr"
	"tabcommerce.io/api/internal/modules/notifications"
	platformhttp "tabcommerce.io/platform/http"
)

func TestInvitationEmailProviderRequired(t *testing.T) {
	err := mapError(&adminerr.Error{Status: 409, Code: "email_provider_required", Message: notifications.ErrNoProvider.Error()})
	var body *platformhttp.HumaErrorEnvelope
	if !errors.As(err, &body) || body.GetStatus() != 409 || body.ErrorBody.Code != "email_provider_required" || body.ErrorBody.Message != notifications.ErrNoProvider.Error() {
		t.Fatal(err)
	}
}
