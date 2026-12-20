package cart

import (
	"context"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/storefront/internal/modules/cart"
)

type plansInput struct {
	Selection
	Quantity  int64 `query:"quantity" default:"1" minimum:"1" maximum:"999"`
	ProductID int64 `query:"product_id" required:"true" minimum:"1"`
}
type purchaseInput struct {
	Selection
	Body cart.PurchaseInput
}
type purchaseCheckout struct {
	Selection
	Body cart.PurchaseCheckout
}
type purchaseAction struct {
	Selection
	Contract uuid.UUID `path:"contract"`
	Body     cart.PurchaseAction
}
type purchaseDate struct {
	Selection
	Contract uuid.UUID `path:"contract"`
	Body     cart.PurchaseDate
}
type purchaseRetryInput struct {
	Selection
	Contract uuid.UUID `path:"contract"`
	Body     cart.PurchaseRetry
}
type purchasePaymentInput struct {
	Selection
	Contract uuid.UUID `path:"contract"`
	Body     struct {
		OrderNumber string `json:"order_number" pattern:"^[A-Za-z0-9-]{1,40}$"`
	}
}
type purchaseCard struct {
	Selection
	Contract uuid.UUID `path:"contract"`
	Body     cart.PurchaseCard
}
type purchaseOutput[T any] struct {
	Body platformhttp.Envelope[T]
}

func registerPurchases(api huma.API, svc *cart.Service, fail func(context.Context, error) error, visit func(context.Context, Selection) cart.Visit) {
	op := func(id, method, path string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: path, MaxBodyBytes: 8192}
	}
	huma.Register(api, op("getPurchasePlans", "GET", apiPrefix+"purchase-plans"), func(ctx context.Context, in *plansInput) (*purchaseOutput[cart.PurchasePlans], error) {
		out, err := svc.PurchasePlans(ctx, visit(ctx, in.Selection), in.ProductID, in.Quantity)
		if err != nil {
			return nil, fail(ctx, err)
		}
		return &purchaseOutput[cart.PurchasePlans]{platformhttp.Data(out)}, nil
	})
	huma.Register(api, op("getPurchaseContracts", "GET", purchasesPath), func(ctx context.Context, in *Selection) (*purchaseOutput[cart.PurchaseContracts], error) {
		out, err := svc.Purchases(ctx, visit(ctx, *in))
		if err != nil {
			return nil, fail(ctx, err)
		}
		return &purchaseOutput[cart.PurchaseContracts]{platformhttp.Data(out)}, nil
	})
	huma.Register(api, op("quotePurchase", "POST", purchasesPath+"/quote"), func(ctx context.Context, in *purchaseInput) (*purchaseOutput[cart.PurchaseQuote], error) {
		out, err := svc.QuotePurchase(ctx, visit(ctx, in.Selection), in.Body)
		if err != nil {
			return nil, fail(ctx, err)
		}
		return &purchaseOutput[cart.PurchaseQuote]{platformhttp.Data(out)}, nil
	})
	// Match cart checkout's allowance for two addresses and a UTF-8 order note.
	checkout := op("checkoutPurchase", "POST", purchasesPath+"/checkout")
	checkout.MaxBodyBytes = 128 << 10
	huma.Register(api, checkout, func(ctx context.Context, in *purchaseCheckout) (*completedOutput, error) {
		out, err := svc.CheckoutPurchase(ctx, visit(ctx, in.Selection), in.Body)
		if err != nil {
			return nil, fail(ctx, err)
		}
		return &completedOutput{platformhttp.Data(*out)}, nil
	})
	huma.Register(api, op("changePurchase", "POST", purchasesPath+"/{contract}/actions"), func(ctx context.Context, in *purchaseAction) (*purchaseOutput[cart.PurchaseContracts], error) {
		out, err := svc.ChangePurchase(ctx, visit(ctx, in.Selection), in.Contract, in.Body)
		if err != nil {
			return nil, fail(ctx, err)
		}
		return &purchaseOutput[cart.PurchaseContracts]{platformhttp.Data(out)}, nil
	})
	huma.Register(api, op("quotePurchaseChange", "POST", purchasesPath+"/{contract}/quote"), func(ctx context.Context, in *purchaseDate) (*purchaseOutput[cart.PurchaseQuote], error) {
		out, err := svc.QuotePurchaseChange(ctx, visit(ctx, in.Selection), in.Contract, in.Body)
		if err != nil {
			return nil, fail(ctx, err)
		}
		return &purchaseOutput[cart.PurchaseQuote]{platformhttp.Data(out)}, nil
	})
	huma.Register(api, op("retryPurchasePayment", "POST", purchasesPath+"/{contract}/retry"), func(ctx context.Context, in *purchaseRetryInput) (*completedOutput, error) {
		out, err := svc.RetryPurchase(ctx, visit(ctx, in.Selection), in.Contract, in.Body)
		if err != nil {
			return nil, fail(ctx, err)
		}
		return &completedOutput{platformhttp.Data(*out)}, nil
	})
	huma.Register(api, op("continuePurchasePayment", "POST", purchasesPath+"/{contract}/payment"), func(ctx context.Context, in *purchasePaymentInput) (*completedOutput, error) {
		out, err := svc.ContinuePurchase(ctx, visit(ctx, in.Selection), in.Contract, in.Body.OrderNumber)
		if err != nil {
			return nil, fail(ctx, err)
		}
		return &completedOutput{platformhttp.Data(*out)}, nil
	})
	huma.Register(api, op("replacePurchaseCard", "POST", purchasesPath+"/{contract}/card"), func(ctx context.Context, in *purchaseCard) (*purchaseOutput[cart.PurchaseContracts], error) {
		out, err := svc.ReplacePurchaseCard(ctx, visit(ctx, in.Selection), in.Contract, in.Body)
		if err != nil {
			return nil, fail(ctx, err)
		}
		return &purchaseOutput[cart.PurchaseContracts]{platformhttp.Data(out)}, nil
	})
}
