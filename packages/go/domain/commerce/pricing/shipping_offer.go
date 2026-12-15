package pricing

import "slices"

func (s *actionState) shippingOffer(a CartAction, eligible []int64, e *actionEffect) error {
	if len(a.Zones) == 0 || len(a.Methods) == 0 || slices.Contains(a.Zones, "") || slices.Contains(a.Methods, "") {
		return ErrDefinition
	}
	if len(eligible) > 0 && slices.Contains(a.Zones, s.facts.Zone) && slices.Contains(a.Methods, s.facts.Method) {
		e.shipping = s.shipping
	}
	return nil
}
