package catalogstock

import (
	"tabcommerce.io/domain/commerce/inventory"
	"tabcommerce.io/domain/commerce/pricing"
)

// GiftOffer carries a market-visible variant's price and surplus after paid units.
type GiftOffer struct {
	Stock     pricing.PromotionGiftStock
	Owner     int64
	Visible   bool
	CompareAt *int64
}

// ResolveGift uses the same market, inventory snapshot and eligible locations as the paid cart.
func ResolveGift(market Market, managed bool, id int64, row CartProductsRow, stocks map[int64]inventory.Stock, locations []int64, paid map[int64]int64) (GiftOffer, error) {
	if id <= 0 || id != row.ConcreteID || row.NeedsVariant || row.Status != "active" || !row.OnlineStore {
		return GiftOffer{}, nil
	}
	price, err := market.Price(row.ProductID, row.VariantID, row.RegularPrice, row.SalePrice, 0)
	if err != nil || !price.Visible {
		return GiftOffer{}, err
	}
	offer := GiftOffer{Visible: true, CompareAt: price.CompareAt, Stock: pricing.PromotionGiftStock{UnitMinor: price.Unit, Available: 1_000_000}}
	if managed && row.OwnerID > 0 {
		offer.Owner = row.OwnerID
		stock := stocks[row.OwnerID]
		var named int64
		for _, loc := range locations {
			named += stock.NamedAvailable(loc)
		}
		offer.Stock.Available = max(0, min(named, stock.NativeAvailable())-paid[row.OwnerID])
	} else if row.StockStatus == "outofstock" {
		offer.Stock.Available = 0
	}
	return offer, nil
}
