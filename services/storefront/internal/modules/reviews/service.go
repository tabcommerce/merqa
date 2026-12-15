// Package reviews serves product reviews from the store's own tables: the
// public list, a buyer's reviewable purchases and the reviews they write.
package reviews

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	model "tabcommerce.io/domain/reviews"
	"tabcommerce.io/platform/reviewtoken"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	"tabcommerce.io/storefront/internal/storeapi"
)

var ErrIdentity = errors.New("sign in or open your review email link")
var ErrPurchase = errors.New("this completed purchase does not contain a reviewable product")
var ErrPreviewReadOnly = errors.New("theme previews cannot submit or manage reviews")

type Deps struct {
	DB         *pgxpool.Pool
	ListPublic func(context.Context, uuid.UUID, Filter) (model.List, error)
	// Host resolves a storefront host; ReadHost also resolves theme previews (read-only).
	Host     func(context.Context, string) (uuid.UUID, error)
	ReadHost func(context.Context, string) (uuid.UUID, bool, error)
	// Key returns the store's review capability key.
	Key func(context.Context, uuid.UUID) ([]byte, error)
	// Customer resolves a signed-in account session to the store customer.
	Customer func(ctx context.Context, store uuid.UUID, session string) (int64, error)
	Now      func() time.Time
	// Intake is the store's buyer review intake (the API of the same process): reviews with photos
	// or video, uploads and the buyer's own previews. nil: text reviews only.
	Intake model.BuyerIntake
	// Limits bound review submissions per review link and client address.
	Limits SubmitLimits
}
type Service struct {
	deps    Deps
	limiter submitLimiter
}

func New(d Deps) *Service {
	limits := d.Limits.withDefaults()
	s := &Service{deps: d}
	s.limiter.links.Window, s.limiter.links.Limit = limits.Window, limits.PerLink
	s.limiter.addresses.Window, s.limiter.addresses.Limit = limits.Window, limits.PerAddress
	return s
}

func (s *Service) now() time.Time {
	if s.deps.Now != nil {
		return s.deps.Now()
	}
	return time.Now()
}

// SetIntake connects the buyer review intake once the process that owns it has started. Call it
// before the server takes requests.
func (s *Service) SetIntake(intake model.BuyerIntake) { s.deps.Intake = intake }

type Input struct {
	Shopper storeapi.Shopper `json:"-"`
	// OrderNumber selects one of a signed-in customer's orders (the number shoppers see).
	OrderNumber string  `json:"order_number,omitempty" maxLength:"64"`
	ProductID   int64   `json:"product_id" minimum:"0"`
	Token       string  `json:"token,omitempty" maxLength:"2048"`
	Rating      int     `json:"rating,omitempty" minimum:"0" maximum:"5"`
	Text        string  `json:"text,omitempty" maxLength:"5000"`
	Key         string  `json:"idempotency_key,omitempty" maxLength:"100"`
	Version     string  `json:"expected_version,omitempty" maxLength:"64"`
	MediaIDs    []int64 `json:"media_ids,omitempty" maxItems:"6"`
	Name        string  `json:"name,omitempty" maxLength:"200"`
	MIME        string  `json:"mime_type,omitempty" maxLength:"100"`
	Bytes       string  `json:"bytes,omitempty" maxLength:"27962028"`
	ID          int64   `json:"id,omitempty" minimum:"0"`
}
type Context struct {
	Orders []Order `json:"orders"`
}
type Order struct {
	Number string       `json:"order_number"`
	Items  []model.Item `json:"items"`
}
type Filter struct {
	ProductID int64 `json:"product_id" minimum:"1"`
	Page      int   `json:"page,omitempty" minimum:"0" maximum:"10000"`
	Rating    int   `json:"rating,omitempty" minimum:"0" maximum:"5"`
	MediaOnly bool  `json:"media_only,omitempty"`
}

func (s *Service) resolveHost(ctx context.Context, host string) (uuid.UUID, bool, error) {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(host)
	if s.deps.ReadHost != nil {
		return s.deps.ReadHost(ctx, host)
	}
	id, err := s.deps.Host(ctx, host)
	return id, false, err
}

func (s *Service) writeStore(ctx context.Context, host string) (uuid.UUID, error) {
	id, preview, err := s.resolveHost(ctx, host)
	if err != nil {
		return uuid.Nil, err
	}
	if preview {
		return uuid.Nil, ErrPreviewReadOnly
	}
	return id, nil
}

// Binding ties a review link to one order and its buyer without carrying the order key. It is the
// value Jobs seals into an invitation link (NativeInvitationOrders): the two must stay the same.
func Binding(order int64, email, orderKey string) string {
	sum := sha256.Sum256([]byte(strconv.FormatInt(order, 10) + "\n" + strings.ToLower(strings.TrimSpace(email)) + "\n" + orderKey))
	return hex.EncodeToString(sum[:])
}

type purchase struct {
	order  int64
	number string
	email  string
	name   string
	items  []purchasedItem
}

type purchasedItem struct {
	ProductID int64  `json:"product_id"`
	Name      string `json:"name"`
	Image     string `json:"image"`
	Quantity  int    `json:"quantity"`
	Published bool   `json:"published"`
	ReviewID  *int64 `json:"review_id"`
	Rating    int    `json:"rating"`
	Body      string `json:"body"`
	Status    string `json:"status"`
	Version   int64  `json:"version"`
}

// purchases are the completed orders the caller proved are theirs: the order a
// review link names, or a signed-in customer's own.
func (s *Service) purchases(ctx context.Context, store uuid.UUID, session string, in Input) ([]purchase, error) {
	args := sqlc.ReviewablePurchasesParams{}
	binding := ""
	switch {
	case in.Token != "":
		key, err := s.deps.Key(ctx, store)
		if err != nil {
			return nil, ErrIdentity
		}
		claim, err := reviewtoken.Verify(key, in.Token, store.String(), s.deps.Now())
		if err != nil || claim.Order < 1 {
			return nil, ErrIdentity
		}
		args.OrderID, binding = claim.Order, claim.Binding
	case session != "" && s.deps.Customer != nil:
		customer, err := s.deps.Customer(ctx, store, session)
		if err != nil || customer < 1 {
			return nil, ErrIdentity
		}
		args.CustomerID = customer
	default:
		return nil, ErrIdentity
	}
	rows, err := sqlc.New(s.deps.DB).ReviewablePurchases(ctx, args)
	if err != nil {
		return nil, err
	}
	out := make([]purchase, 0, len(rows))
	for _, r := range rows {
		if binding != "" && subtle.ConstantTimeCompare([]byte(Binding(r.ID, r.Email, r.OrderKey)), []byte(binding)) != 1 {
			return nil, ErrIdentity
		}
		if in.OrderNumber != "" && in.OrderNumber != r.Number {
			if binding != "" {
				return nil, ErrIdentity
			}
			continue
		}
		p := purchase{order: r.ID, number: r.Number, email: r.Email, name: r.Name}
		if err := json.Unmarshal(r.Items, &p.items); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func (i purchasedItem) public() model.Item {
	out := model.Item{ProductID: i.ProductID, Name: i.Name, Image: i.Image, ReviewsAllowed: true, Published: i.Published, Quantity: i.Quantity}
	if i.ReviewID != nil {
		out.Review = &model.Review{ID: *i.ReviewID, ProductID: i.ProductID, ProductName: i.Name, Text: i.Body, Rating: i.Rating, Verified: true,
			Status: i.Status, Version: strconv.FormatInt(i.Version, 10), Media: []model.Media{}, Replies: []model.Reply{}}
	}
	return out
}

// Context lists what the buyer may review.
func (s *Service) Context(ctx context.Context, host, session string, in Input) (Context, error) {
	store, err := s.writeStore(ctx, host)
	if err != nil {
		return Context{}, err
	}
	rows, err := s.purchases(ctx, store, session, in)
	if err != nil {
		return Context{}, err
	}
	out := Context{Orders: []Order{}}
	var ids []int64
	reviewed := make(map[int64]*model.Review)
	for _, p := range rows {
		items := []model.Item{}
		for _, i := range p.items {
			if i.Quantity > 0 && i.Published && (in.ProductID == 0 || i.ProductID == in.ProductID) {
				item := i.public()
				items = append(items, item)
				if item.Review != nil {
					ids = append(ids, item.Review.ID)
					reviewed[item.Review.ID] = item.Review
				}
			}
		}
		if len(items) > 0 {
			out.Orders = append(out.Orders, Order{Number: p.number, Items: items})
		}
	}
	if len(ids) > 0 && s.deps.Intake != nil {
		media, err := s.deps.Intake.Attachments(ctx, store, ids)
		if err != nil {
			return Context{}, err
		}
		for id, attachments := range media {
			reviewed[id].Media = attachments
		}
	}
	return out, nil
}

// List is the public list of a product's approved reviews.
func (s *Service) List(ctx context.Context, host string, in Filter) (model.List, error) {
	store, _, err := s.resolveHost(ctx, host)
	if err != nil {
		return model.List{}, err
	}
	return s.deps.ListPublic(ctx, store, in)
}

// bought is the purchase a review of the product belongs to: the first of the proved purchases
// that still holds it, as the facts the intake checks. A storefront review is bound to its order.
func bought(rows []purchase, product int64) (model.Purchase, purchasedItem, bool) {
	for _, p := range rows {
		for _, i := range p.items {
			if i.ProductID == product && i.Quantity >= 1 && i.Published {
				return model.Purchase{OrderID: p.order, Number: p.number, Email: p.email, Name: p.name, Status: "completed",
					Binding: "order:" + strconv.FormatInt(p.order, 10),
					Items:   []model.Item{{ProductID: i.ProductID, Name: i.Name, Quantity: i.Quantity, Published: true, ReviewsAllowed: true}}}, i, true
			}
		}
	}
	return model.Purchase{}, purchasedItem{}, false
}

// intakeError words the intake's outcomes for the buyer.
func intakeError(err error) error {
	fail := func(status int, code, message string) error {
		return &storeapi.Error{Status: status, Code: code, Message: message}
	}
	switch {
	case errors.Is(err, model.ErrBuyerNotEligible):
		return ErrPurchase
	case errors.Is(err, model.ErrBuyerInvalid):
		return fail(422, "invalid_review", "Check your review and its photos, then try again.")
	case errors.Is(err, model.ErrBuyerConflict):
		return fail(409, "review_changed", "This review changed. Reload and try again.")
	case errors.Is(err, model.ErrBuyerMediaLimit):
		return fail(422, "review_media_limit", "This review cannot take another photo or video.")
	case errors.Is(err, model.ErrBuyerMediaRejected):
		return fail(422, "invalid_media_upload", "Use a JPEG, PNG or WebP photo up to 5 MB, or an MP4 or WebM video up to 20 MB.")
	case errors.Is(err, model.ErrBuyerMediaPending):
		return fail(409, "in_progress", "Your file is still being checked. Try again in a moment.")
	case errors.Is(err, model.ErrBuyerMediaNotFound):
		return fail(404, "review_media_not_found", "This photo or video is not available.")
	case errors.Is(err, model.ErrBuyerMediaUnavailable):
		return storeapi.Unavailable()
	}
	return err
}

// Submit saves the buyer's review of a purchased product. It waits for the
// merchant's moderation before it is public.
func (s *Service) Submit(ctx context.Context, host, session string, in Input) (model.Review, error) {
	store, err := s.writeStore(ctx, host)
	if err != nil {
		return model.Review{}, err
	}
	// One link (or session) and one address submit only so often, whatever becomes of the attempt:
	// one with a bad link or an invalid review counts too.
	if !s.limiter.allow(s.now(), in.Token, session, in.Shopper.IP) {
		return model.Review{}, &storeapi.Error{Status: 429, Code: "review_rate_limited", Message: "Too many review submissions. Try again later."}
	}
	if in.Rating < 1 || in.Rating > 5 || strings.TrimSpace(in.Text) == "" {
		return model.Review{}, &storeapi.Error{Status: 422, Code: "invalid_review", Message: "Choose a rating and write your review."}
	}
	if len(in.MediaIDs) > 0 && s.deps.Intake == nil {
		return model.Review{}, storeapi.Unavailable()
	}
	rows, err := s.purchases(ctx, store, session, in)
	if err != nil {
		return model.Review{}, err
	}
	purchase, item, found := bought(rows, in.ProductID)
	if !found {
		return model.Review{}, ErrPurchase
	}
	reviewed := item.ReviewID != nil
	if s.deps.Intake != nil {
		out, err := s.deps.Intake.Submit(ctx, store, purchase, model.BuyerReview{ProductID: in.ProductID, Rating: in.Rating, Text: in.Text, Key: in.Key, Version: in.Version, MediaIDs: in.MediaIDs})
		if err != nil {
			return model.Review{}, intakeError(err)
		}
		out.ProductName, out.Status = item.Name, "unapproved"
		return out, nil
	}
	if in.Version != "" && in.Version != strconv.FormatInt(item.Version, 10) && reviewed {
		return model.Review{}, &storeapi.Error{Status: 409, Code: "review_changed", Message: "This review changed. Reload and try again."}
	}
	author := purchase.Name
	if author == "" {
		author = "Customer"
	}
	saved, err := sqlc.New(s.deps.DB).SaveBuyerReview(ctx, sqlc.SaveBuyerReviewParams{SourceID: store, ProductID: in.ProductID,
		PurchaseBinding: purchase.Binding, Rating: int16(in.Rating), Body: strings.TrimSpace(in.Text), Author: author, AuthorEmail: purchase.Email})
	if err != nil {
		return model.Review{}, err
	}
	return model.Review{ID: saved.ID, ProductID: in.ProductID, ProductName: item.Name, Reviewer: author, Text: strings.TrimSpace(in.Text), Rating: in.Rating, Verified: true,
		CreatedAt: saved.CreatedAt.UTC().Format(time.RFC3339), Status: saved.Status, Version: strconv.FormatInt(saved.Version, 10), Media: []model.Media{}, Replies: []model.Reply{}}, nil
}

type PrivateMedia struct {
	MIME  string `json:"mime_type"`
	Bytes string `json:"bytes"`
}

// Upload stages one photo or video for the review the buyer is writing. It is private: Jobs
// validates it, and it is shown to shoppers only with the approved review.
func (s *Service) Upload(ctx context.Context, host, session string, in Input) (model.Media, error) {
	store, err := s.writeStore(ctx, host)
	if err != nil {
		return model.Media{}, err
	}
	if s.deps.Intake == nil {
		return model.Media{}, storeapi.Unavailable()
	}
	body, err := base64.StdEncoding.DecodeString(in.Bytes)
	if err != nil || len(body) == 0 {
		return model.Media{}, intakeError(model.ErrBuyerMediaRejected)
	}
	rows, err := s.purchases(ctx, store, session, in)
	if err != nil {
		return model.Media{}, err
	}
	purchase, _, found := bought(rows, in.ProductID)
	if !found {
		return model.Media{}, ErrPurchase
	}
	out, err := s.deps.Intake.Upload(ctx, store, purchase, model.BuyerUpload{ProductID: in.ProductID, Key: in.Key, Name: in.Name, MIME: in.MIME, Body: body})
	return out, intakeError(err)
}

// Media reads one validated attachment of the buyer's own review back from private storage.
func (s *Service) Media(ctx context.Context, host, session string, in Input) (PrivateMedia, error) {
	store, err := s.writeStore(ctx, host)
	if err != nil {
		return PrivateMedia{}, err
	}
	if s.deps.Intake == nil {
		return PrivateMedia{}, storeapi.Unavailable()
	}
	rows, err := s.purchases(ctx, store, session, in)
	if err != nil {
		return PrivateMedia{}, err
	}
	purchase, _, found := bought(rows, in.ProductID)
	if !found {
		return PrivateMedia{}, ErrPurchase
	}
	out, err := s.deps.Intake.Preview(ctx, store, purchase, in.ProductID, in.ID)
	if err != nil {
		return PrivateMedia{}, intakeError(err)
	}
	return PrivateMedia{MIME: out.MIME, Bytes: base64.StdEncoding.EncodeToString(out.Body)}, nil
}

// RequestLink and Unsubscribe belong to the review mail pipeline, which the Storefront does not run.
func (s *Service) RequestLink(ctx context.Context, host, _, _, _ string) error {
	if _, err := s.writeStore(ctx, host); err != nil {
		return err
	}
	return storeapi.Unavailable()
}

func (s *Service) Unsubscribe(ctx context.Context, host, _ string) error {
	if _, err := s.writeStore(ctx, host); err != nil {
		return err
	}
	return storeapi.Unavailable()
}
