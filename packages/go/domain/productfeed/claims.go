package productfeed

import (
	"errors"
	"strconv"
	"strings"

	"tabcommerce.io/domain/merchantfeed"
)

const reservedOfferPrefix = "merqa-fallback-"

// ClaimFacts are read from one verified P2 generation. Meta is keyed by the
// original WP key, not by an arbitrary field of the public canonical document.
// A projected but empty custom field has an explicit empty entry.
type ClaimFacts struct {
	ID, ParentID int64
	SKU          string
	Meta         map[string]string
}

type Candidate struct {
	OwnerID   int64  `json:"owner_id"`
	Preferred string `json:"preferred"`
}

// ClaimCandidate applies a rule to one item (or independently to its group
// parent). ID rules are injective and their result needs no database claim.
func ClaimCandidate(rule merchantfeed.OfferRule, item ClaimFacts, parent *ClaimFacts) (Candidate, error) {
	if !rule.Valid() || item.ID <= 0 || parent != nil && (parent.ID <= 0 || parent.ID != item.ParentID) {
		return Candidate{}, errors.New("invalid feed claim input")
	}
	number := strconv.FormatInt(item.ID, 10)
	c := Candidate{OwnerID: item.ID, Preferred: number}
	if rule.Base == "id" {
		// Even a valid affix can make the complete identifier exceed 50 characters.
		if v, ok := rule.ForID(item.ID); ok && !strings.HasPrefix(strings.ToLower(v), reservedOfferPrefix) {
			c.Preferred = v
		}
		return c, nil
	}
	read := func(f ClaimFacts) (string, error) {
		if rule.Base != "meta" {
			return strings.TrimSpace(f.SKU), nil
		}
		v, ok := f.Meta[rule.Key]
		if !ok {
			return "", errors.New("feed custom field not projected")
		}
		return strings.TrimSpace(v), nil
	}
	v, err := read(item)
	if err != nil {
		return Candidate{}, err
	}
	if v == "" && item.ParentID != 0 && (rule.Base != "meta" || rule.Inherit) {
		if parent == nil {
			return Candidate{}, errors.New("feed claim parent not loaded")
		}
		v, err = read(*parent)
		if err != nil {
			return Candidate{}, err
		}
	}
	if v == "" {
		c.Preferred = rule.FallbackPrefix + number
		return c, nil
	}
	if rule.Base == "sku_and_id" {
		v += "_" + number
	}
	if v, ok := merchantfeed.NormalizeOfferID(rule.Prefix + v + rule.Suffix); ok && !strings.HasPrefix(strings.ToLower(v), reservedOfferPrefix) {
		c.Preferred = v
	}
	return c, nil
}

type Claim struct {
	Candidate
	OfferID string `json:"offer_id"`
}

type ClaimPlan struct {
	Offers          map[int64]string
	Release, Insert []Claim
}

// AllocateClaims plans one ordered page within one (store, source, rule, item/group)
// partition. Read old rows matching the page owners, preferred IDs or fallback
// numbers. observed contains only positively checked prior owners from the same
// locked complete generation: absent key = unknown, explicit "" = gone. Never
// infer deletion from absence on a page or in a particular market/language.
func AllocateClaims(page []Candidate, old []Claim, observed map[int64]string) (ClaimPlan, error) {
	p := ClaimPlan{Offers: make(map[int64]string, len(page))}
	inputs := make(map[int64]string, len(page))
	for _, c := range page {
		if c.OwnerID <= 0 || !merchantfeed.ValidOfferID(c.Preferred) || strings.HasPrefix(strings.ToLower(c.Preferred), reservedOfferPrefix) {
			return ClaimPlan{}, errors.New("invalid feed candidate")
		}
		if prev, ok := inputs[c.OwnerID]; ok && prev != c.Preferred {
			return ClaimPlan{}, errors.New("conflicting feed candidate")
		}
		inputs[c.OwnerID] = c.Preferred
	}
	owners := make(map[string]int64, len(old))
	byID := make(map[int64]Claim, len(old))
	vacated := make(map[string]bool)
	for _, row := range old {
		current, checked := observed[row.OwnerID]
		input, onPage := inputs[row.OwnerID]
		if onPage {
			if checked && input != current {
				return ClaimPlan{}, errors.New("feed owner changed during allocation")
			}
			current, checked = input, true
		}
		// Off-page fallbacks can still be needed if the new preferred value is
		// itself taken. Re-evaluate those on their owner's page, not here.
		isNumericFallback := row.OfferID == strconv.FormatInt(row.OwnerID, 10) || strings.HasPrefix(row.OfferID, reservedOfferPrefix)
		if checked && current != row.Preferred && current != row.OfferID && (current == "" || onPage || !isNumericFallback) {
			p.Release = append(p.Release, row)
			vacated[row.OfferID] = true
			continue
		}
		byID[row.OwnerID] = row
		owners[row.OfferID] = row.OwnerID
	}
	for _, c := range page {
		if _, ok := p.Offers[c.OwnerID]; ok { // repeated group parent
			continue
		}
		// Keep previously published fallbacks on retry. Only promote one
		// when this observation actually retires the wanted value's owner;
		// a free number alone is not a reason to renumber a live offer.
		if prior, ok := byID[c.OwnerID]; ok && prior.Preferred == c.Preferred && !vacated[c.Preferred] {
			p.Offers[c.OwnerID] = prior.OfferID
			continue
		}
		value := c.Preferred
		if owner := owners[value]; owner != 0 && owner != c.OwnerID {
			value = strconv.FormatInt(c.OwnerID, 10)
			if owner = owners[value]; owner != 0 && owner != c.OwnerID {
				value = reservedOfferPrefix + value
			}
		}
		p.Offers[c.OwnerID] = value
		row := Claim{Candidate: c, OfferID: value}
		if prior, ok := byID[c.OwnerID]; ok {
			if row == prior {
				continue
			}
			p.Release = append(p.Release, prior)
			delete(owners, prior.OfferID)
		}
		owners[value] = c.OwnerID
		p.Insert = append(p.Insert, row)
	}
	return p, nil
}
