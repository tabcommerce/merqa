package forms

import (
	"context"

	"github.com/danielgtaylor/huma/v2"

	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/storefront/internal/modules/forms"
	"tabcommerce.io/storefront/internal/storeapi"
)

func registerWithdrawal(api huma.API, s *forms.Service, op func(string, string) huma.Operation, failure func(error) error) {
	type input struct {
		Market string `query:"market" maxLength:"32"`
		Locale string `query:"locale" maxLength:"16"`
		Body   storeapi.WithdrawalInput
	}
	for _, step := range []string{"review", "confirm"} {
		huma.Register(api, op("withdrawal-"+step, "withdrawal/"+step), func(ctx context.Context, in *input) (*output[storeapi.WithdrawalResult], error) {
			q := ctx.Value(requestKey{}).(request)
			out, err := s.Withdrawal(ctx, q.host, in.Market, in.Locale, q.shopper, step == "confirm", in.Body)
			if err != nil {
				return nil, failure(err)
			}
			return &output[storeapi.WithdrawalResult]{Body: platformhttp.Data(out)}, nil
		})
	}
}
