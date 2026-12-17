package imports

import (
	"time"

	module "tabcommerce.io/api/internal/modules/imports"
	platformhttp "tabcommerce.io/platform/http"
)

type response[T any] struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[T]
}

// Session is the store's migration session. It never contains the pairing's private key.
type Session struct {
	ID         string `json:"id" format:"uuid"`
	Revision   int64  `json:"revision" doc:"Send it with every command; a command on an older revision is refused with import_session_conflict."`
	SourceKind string `json:"source_kind" enum:"woo_migrator,shopify"`
	State      string `json:"state" enum:"pairing,connected,expired"`
	// Pairing is absent once the session expired.
	Pairing *Pairing `json:"pairing,omitempty"`
	// Source is absent until a source is connected.
	Source *Source `json:"source,omitempty"`
	// Job is the latest job; absent before the first preview.
	Job       *Job       `json:"job,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	ExpiresAt *time.Time `json:"expires_at" nullable:"true" doc:"When an untouched session is destroyed. Every saved change moves it."`
}

type Pairing struct {
	PublicKey string `json:"public_key" doc:"Base64 Ed25519 public key for the source reader's MERQA_MIGRATOR_PUBLIC_KEY."`
}

type Source struct {
	ID  string `json:"id" format:"uuid" doc:"Changes when a different site is connected."`
	URL string `json:"url"`
}

type Job struct {
	Report     *module.ReconciliationReport `json:"report,omitempty"`
	ID         string                       `json:"id" format:"uuid"`
	Kind       string                       `json:"kind" enum:"preview,write"`
	State      string                       `json:"state" enum:"queued,running,stopped,completed,failed,cancelled"`
	ErrorClass string                       `json:"error_class" enum:",source_url_invalid,source_connect_failed,source_timeout_failed,source_redirect_refused,source_reader_not_found,source_pairing_refused,source_guard_unavailable,source_unavailable,source_invalid,source_version_mismatch,target_write_failed" doc:"Why a failed job stopped; empty otherwise."`
	StartedAt  time.Time                    `json:"started_at"`
	FinishedAt *time.Time                   `json:"finished_at" nullable:"true"`
	Resources  []JobResource                `json:"resources"`
	Issues     []JobIssue                   `json:"issues"`
}

type JobResource struct {
	Resource  string           `json:"resource" enum:"terms,products,variations,media,customers,orders,reviews,content,menus,translations,redirection,rankmath_redirects"`
	State     string           `json:"state" enum:"pending,running,completed"`
	Count     int64            `json:"count" doc:"Records read so far; final once the resource is completed."`
	Breakdown map[string]int64 `json:"breakdown" doc:"Counts per product type, term kind, MIME type, order status, review state or content type."`
	Samples   []Sample         `json:"samples"`
}

type JobIssue struct {
	Code    string   `json:"code" enum:"nested_categories,duplicate_term_slugs,products_in_several_category_branches,term_check_truncated"`
	Count   int64    `json:"count"`
	Samples []Sample `json:"samples"`
}

type Sample struct {
	ID         string            `json:"id" doc:"The record's ID at the source."`
	Label      string            `json:"label"`
	Attributes map[string]string `json:"attributes"`
}

type ShopifyCredentials struct {
	ClientID     string `json:"client_id" writeOnly:"true"`
	ClientSecret string `json:"client_secret" writeOnly:"true"`
}

type ConnectInput struct {
	Revision int64               `json:"revision" minimum:"1"`
	URL      string              `json:"url" minLength:"1" maxLength:"2048" doc:"WordPress site or canonical Shopify HTTPS URL."`
	Shopify  *ShopifyCredentials `json:"shopify,omitempty" writeOnly:"true" doc:"Dev Dashboard credentials for an app installed in the same organization. Omit for WordPress."`
}

type CommandInput struct {
	Revision int64 `json:"revision" minimum:"1"`
}

func samples(in []module.PreviewSample) []Sample {
	out := make([]Sample, 0, len(in))
	for _, s := range in {
		out = append(out, Sample{ID: s.ID, Label: s.Label, Attributes: s.Attributes})
	}
	return out
}

func session(s module.Session) Session {
	out := Session{ID: s.ID.String(), Revision: s.Revision, SourceKind: s.SourceKind, State: s.State, CreatedAt: s.CreatedAt, UpdatedAt: s.UpdatedAt}
	if s.State != module.SessionExpired {
		out.ExpiresAt = &s.ExpiresAt
		if s.PublicKey != "" {
			out.Pairing = &Pairing{PublicKey: s.PublicKey}
		}
	}
	if s.SourceURL != "" {
		out.Source = &Source{ID: s.SourceID.String(), URL: s.SourceURL}
	}
	if j := s.Job; j != nil {
		job := Job{Report: j.Report, ID: j.ID.String(), Kind: j.Kind, State: j.State, ErrorClass: j.ErrorClass, StartedAt: j.StartedAt, FinishedAt: j.FinishedAt,
			Resources: make([]JobResource, 0, len(j.Resources)), Issues: make([]JobIssue, 0, len(j.Issues))}
		for _, r := range j.Resources {
			job.Resources = append(job.Resources, JobResource{Resource: r.Resource, State: r.State, Count: r.Count, Breakdown: r.Breakdown, Samples: samples(r.Samples)})
		}
		for _, i := range j.Issues {
			job.Issues = append(job.Issues, JobIssue{Code: i.Code, Count: i.Count, Samples: samples(i.Samples)})
		}
		out.Job = &job
	}
	return out
}
