package feeds

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"tabcommerce.io/domain/merchantfeed"
	"tabcommerce.io/domain/productfeed"
)

// GenerationMarket contains only server-resolved values from the pinned catalog snapshot.
type GenerationMarket struct {
	productfeed.Key
	Store, SourceID          uuid.UUID
	Generation               int64
	Origin, Prefix, Currency string
	Rule                     merchantfeed.OfferRule
}

// GenerationItem is one public localized offer. Amounts are already quoted in
// the market currency and scale; the Feed never converts or calculates prices.
type GenerationItem struct {
	ID, GroupID, Title, Description, Path, Image, GTIN, Brand string
	Color, Size                                               string
	ExtraImages                                               []string
	Price                                                     int64
	CompareAt                                                 *int64
	Decimals                                                  int
	InStock                                                   bool
}

type feedItem struct {
	XMLName      xml.Name `xml:"item"`
	ID           string   `xml:"g:id"`
	Group        string   `xml:"g:item_group_id,omitempty"`
	Title        string   `xml:"g:title"`
	Description  string   `xml:"g:description"`
	Link         string   `xml:"g:link"`
	Image        string   `xml:"g:image_link,omitempty"`
	Extra        []string `xml:"g:additional_image_link,omitempty"`
	Price        string   `xml:"g:price"`
	Sale         string   `xml:"g:sale_price,omitempty"`
	Availability string   `xml:"g:availability"`
	Condition    string   `xml:"g:condition"`
	GTIN         string   `xml:"g:gtin,omitempty"`
	Identifier   string   `xml:"g:identifier_exists"`
	Brand        string   `xml:"g:brand,omitempty"`
	Color        string   `xml:"g:color,omitempty"`
	Size         string   `xml:"g:size,omitempty"`
}

var hexColor = regexp.MustCompile(`^#[0-9a-fA-F]{3,8}$`)

func attributeText(raw string) string {
	v := strings.Join(strings.Fields(raw), " ")
	switch v {
	case "-", "--", "—":
		return ""
	}
	return v
}

func feedColor(values ...string) string {
	var colors []string
	// A malformed slash-separated value is invalid as a whole. Lists may
	// still supply other valid colors, in the merchant's original order.
entries:
	for _, raw := range values {
		parts := strings.SplitN(raw, "/", 4)
		if len(parts) > 3 {
			continue
		}
		for i, part := range parts {
			parts[i] = attributeText(part)
			if parts[i] == "" || hexColor.MatchString(parts[i]) || utf8.RuneCountInString(parts[i]) > 40 {
				continue entries
			}
		}
		for _, part := range parts {
			if !slices.ContainsFunc(colors, func(c string) bool { return strings.EqualFold(c, part) }) {
				colors = append(colors, part)
				if len(colors) == 3 {
					break entries
				}
			}
		}
	}
	result := strings.Join(colors, "/")
	if utf8.RuneCountInString(result) > 100 {
		return ""
	}
	return result
}

func feedSize(values ...string) string {
	var size string
	for _, raw := range values {
		v := attributeText(raw)
		if v == "" {
			continue
		}
		if utf8.RuneCountInString(v) > 100 || size != "" && size != v {
			return ""
		}
		size = v
	}
	return size
}

func (i GenerationItem) rss(m GenerationMarket) (feedItem, error) {
	if !merchantfeed.ValidOfferID(i.ID) || (i.GroupID != "" && !merchantfeed.ValidOfferID(i.GroupID)) || i.Title == "" || i.Decimals < 0 || i.Decimals > 8 || i.Price < 0 || (i.CompareAt != nil && *i.CompareAt < i.Price) || m.Currency == "" {
		return feedItem{}, errors.New("invalid projected offer")
	}
	p, err := url.ParseRequestURI(i.Path)
	if err != nil || !strings.HasPrefix(i.Path, "/") || strings.HasPrefix(i.Path, "//") || strings.Contains(i.Path, `\`) || p.Host != "" || p.IsAbs() {
		return feedItem{}, errors.New("invalid localized offer path")
	}
	amount := func(n int64) string {
		digits := strconv.FormatInt(n, 10)
		if i.Decimals > 0 {
			if len(digits) <= i.Decimals {
				digits = strings.Repeat("0", i.Decimals+1-len(digits)) + digits
			}
			split := len(digits) - i.Decimals
			digits = digits[:split] + "." + digits[split:]
		}
		return digits + " " + m.Currency
	}
	x := feedItem{ID: i.ID, Group: i.GroupID, Title: i.Title, Description: i.Description, Link: m.Origin + m.Prefix + i.Path, Image: i.Image, Price: amount(i.Price), Availability: "out of stock", Condition: "new", GTIN: i.GTIN, Identifier: "no", Brand: i.Brand}
	x.Color, x.Size = feedColor(i.Color), feedSize(i.Size)
	if x.Description == "" {
		x.Description = i.Title
	}
	if i.CompareAt != nil && *i.CompareAt > i.Price {
		x.Sale = x.Price
		x.Price = amount(*i.CompareAt)
	}
	if i.InStock {
		x.Availability = "in stock"
	}
	if i.GTIN != "" {
		x.Identifier = "yes"
	}
	seen := map[string]bool{i.Image: true, "": true}
	for _, image := range i.ExtraImages {
		if !seen[image] {
			seen[image] = true
			x.Extra = append(x.Extra, image)
			if len(x.Extra) == 10 {
				break
			}
		}
	}
	return x, nil
}

type byteBudget struct {
	dst  io.Writer
	left int64
}

func (b *byteBudget) Write(p []byte) (int, error) {
	if int64(len(p)) > b.left {
		return 0, errFeedTooLarge
	}
	n, err := b.dst.Write(p)
	b.left -= int64(n)
	return n, err
}

// The returned metadata exists only after the producer and the RSS footer complete.
func writeGeneration(dst io.Writer, limit int64, market GenerationMarket, walk func(func(GenerationItem) error) error) (publication, error) {
	h := sha256.New()
	b := &byteBudget{io.MultiWriter(dst, h), limit}
	var items int32
	if _, err := io.WriteString(b, xml.Header+`<rss version="2.0" xmlns:g="http://base.google.com/ns/1.0"><channel>`); err != nil {
		return publication{}, err
	}
	x := xml.NewEncoder(b)
	for _, field := range []struct{ tag, value string }{{"title", market.Origin}, {"link", market.Origin + market.Prefix + "/"}, {"description", market.Market + " / " + market.Language}} {
		if err := x.EncodeElement(field.value, xml.StartElement{Name: xml.Name{Local: field.tag}}); err != nil {
			return publication{}, err
		}
	}
	var writeErr error
	err := walk(func(item GenerationItem) error {
		if writeErr != nil {
			return writeErr
		}
		var row feedItem
		row, writeErr = item.rss(market)
		if writeErr == nil {
			writeErr = x.Encode(row)
		}
		if writeErr == nil {
			items++
		}
		return writeErr
	})
	if err = errors.Join(err, writeErr); err != nil {
		return publication{}, err
	}
	if items == 0 {
		return publication{}, errors.New("no_eligible_items")
	}
	if err = x.Close(); err != nil {
		return publication{}, err
	}
	if _, err = fmt.Fprint(b, "</channel></rss>"); err != nil {
		return publication{}, err
	}
	return publication{FileSize: limit - b.left, Items: items, FileHash: hex.EncodeToString(h.Sum(nil))}, nil
}
