package products

import "testing"

func TestMeasurementAndDeliveryRoundTrip(t *testing.T) {
	s, a := catalogFixture(t)
	name := "Milk"
	m := UnitMeasurement{Unit: "ml", Quantity: "250", ReferenceQuantity: "1000"}
	periods := []DeliveryPeriod{{Country: "DE", Language: "de", Text: "2–3 Werktage"}}
	p, err := s.Create(t.Context(), a, ProductInput{Name: &name, UnitMeasurement: &m, DeliveryPeriods: &periods})
	if err != nil || p.UnitMeasurement == nil || *p.UnitMeasurement != m || len(p.DeliveryPeriods) != 1 || p.DeliveryPeriods[0] != periods[0] {
		t.Fatal(p, err)
	}
	if _, err = s.Update(t.Context(), a, p.ID, ProductInput{UnitMeasurement: &UnitMeasurement{Quantity: "0", ReferenceQuantity: "1", Unit: "kg"}}); err == nil {
		t.Fatal("invalid contents")
	}
	p, err = s.Update(t.Context(), a, p.ID, ProductInput{UnitMeasurement: &UnitMeasurement{}})
	if err != nil || p.UnitMeasurement != nil || len(p.DeliveryPeriods) != 1 {
		t.Fatal(p, err)
	}
}
