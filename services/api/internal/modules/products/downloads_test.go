package products

import (
	"bytes"
	"testing"

	"github.com/google/uuid"

	"tabcommerce.io/domain/downloads"
)

func TestDigitalDraftAndPublication(t *testing.T) {
	t.Setenv("ASSETS_DIR", t.TempDir()+"/assets")
	s, a := catalogFixture(t)
	ctx := t.Context()
	name := "Handbook"
	assignment := &downloads.DigitalAssignment{Offers: []downloads.DigitalOffer{{Files: []downloads.DigitalFile{}}}}
	p, err := s.Create(ctx, a, ProductInput{Name: &name, Publication: &ProductPublication{Status: "draft", OnlineStore: true}, Digital: assignment})
	if err != nil {
		t.Fatal(err)
	}
	active := &ProductPublication{Status: "active", OnlineStore: true}
	if _, err = s.Update(ctx, a, p.ID, ProductInput{Publication: active}); err == nil {
		t.Fatal("published empty delivery")
	}
	data := []byte("%PDF-1.4\n%%EOF")
	f, err := s.UploadDigital(ctx, uuid.New(), "guide.pdf", bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	assignment.Offers[0].Files = []downloads.DigitalFile{f}
	if _, err = s.Update(ctx, a, p.ID, ProductInput{Publication: active, Digital: assignment}); err != nil {
		t.Fatal(err)
	}
	offers, err := s.DigitalOffers(ctx, p.ID)
	if err != nil || len(offers) != 1 || len(offers[0].Files) != 1 || offers[0].Files[0] != f {
		t.Fatalf("read offers: %+v, %v", offers, err)
	}
	if _, err = s.Update(ctx, a, p.ID, ProductInput{Digital: &downloads.DigitalAssignment{Offers: []downloads.DigitalOffer{}}}); err != nil {
		t.Fatal(err)
	}
}
