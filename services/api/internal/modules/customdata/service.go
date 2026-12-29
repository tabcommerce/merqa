package customdata

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"strings"
	"tabcommerce.io/api/internal/modules/audit"
)

type Deps struct {
	Metaobjects Metaobjects
	Preview     func(context.Context, uuid.UUID, uuid.UUID, string, string) (PreviewResult, error)
	Audit       *audit.Log
}
type Service struct{ deps Deps }

func New(deps Deps) *Service {
	if deps.Metaobjects.VAT == nil {
		deps.Metaobjects.VAT = DefaultVATChecker()
	}
	return &Service{deps: deps}
}

// Read runs a fixed operation chosen by the HTTP adapter, never a caller URL.
func (s *Service) Read(ctx context.Context, store uuid.UUID, operation string, in, out any) error {
	return s.deps.Metaobjects.read(ctx, store, operation, in, out)
}

// Write keeps the original JSON: a second decode/encode through interface{}
// would round arbitrary JSON numbers and erase duplicate keys before validation.
func (s *Service) Write(ctx context.Context, actor audit.Actor, operation string, body json.RawMessage, out any) error {
	var err error
	err = s.deps.Metaobjects.write(ctx, actor.StoreID, operation, body, out)
	if s.deps.Audit != nil {
		w := auditMetadata(operation, body)
		var result struct {
			ID             string `json:"id"`
			Revision       string `json:"revision"`
			SchemaRevision string `json:"schema_revision"`
		}
		if err == nil {
			encoded, _ := json.Marshal(out)
			_ = json.Unmarshal(encoded, &result)
			if w.ResourceID == "" {
				w.ResourceID = result.ID
			}
			w.After = map[string]string{"revision": result.Revision, "schema_revision": result.SchemaRevision}
		}
		// A refusal may quote merchant content; audit only that the write was refused.
		auditErr := err
		if err != nil {
			auditErr = errors.New("custom_data_write_refused")
		}
		s.deps.Audit.Record(ctx, actor, w, auditErr)
	}
	return err
}
func auditMetadata(operation string, body json.RawMessage) audit.Write {
	var in struct {
		ID                     string `json:"id"`
		OwnerID                string `json:"owner_id"`
		OwnerType              string `json:"owner_type"`
		ExpectedRevision       string `json:"expected_revision"`
		ExpectedSchemaRevision string `json:"expected_schema_revision"`
		Operations             []struct {
			Key       string `json:"key"`
			Namespace string `json:"namespace"`
			Op        string `json:"op"`
		} `json:"operations"`
	}
	_ = json.Unmarshal(body, &in)
	fields := make([]string, 0, len(in.Operations))
	for _, op := range in.Operations {
		fields = append(fields, op.Namespace+"."+op.Key+":"+op.Op)
	}
	id := in.ID
	resource := "custom_data_" + strings.Split(operation, "/")[0]
	if operation == "metafields/patch" || operation == "contexts/patch" {
		resource = in.OwnerType
		id = in.OwnerID
	}
	return audit.Write{Action: "custom_data." + strings.ReplaceAll(operation, "/", "_"), ResourceType: resource, ResourceID: id, Request: map[string]any{"expected_revision": in.ExpectedRevision, "expected_schema_revision": in.ExpectedSchemaRevision, "fields": fields}}
}
