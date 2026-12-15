package assetstore

import (
	"testing"

	"github.com/google/uuid"
)

func TestObjectPrefixFromStoreIdentity(t *testing.T) {
	id := uuid.New()
	s, err := NewMerchantS3(id, S3Config{Endpoint: "https://objects.example", Region: "us-east-1", Bucket: "media", PublicBase: "https://cdn.example", PathStyle: true}, "id", "secret")
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Prefix(); got != "media/"+id.String()+"/" {
		t.Fatal(got)
	}
	for _, key := range []string{"media/" + uuid.NewString() + "/a", "../file", s.Prefix() + "../private"} {
		if _, err := s.objectURL(key); err == nil {
			t.Fatalf("accepted %q", key)
		}
	}
}
