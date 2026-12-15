package customdata

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"tabcommerce.io/domain/storefront/data"
	"tabcommerce.io/storefront/internal/persistence/postgres/sqlc"
	themerefs "tabcommerce.io/themeproto/refs"
)

var (
	ErrTypeNotFound = errors.New("custom data type not found")
	ErrInvalidQuery = errors.New("unsupported custom data query")
	ErrCursor       = errors.New("invalid custom data cursor")
)

type queryCursor struct {
	ID      int64  `json:"i"`
	Handle  string `json:"h,omitempty"`
	Expires int64  `json:"e"`
}

func cursorMAC(key string, binding []byte, body string) []byte {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte("merqa:customdata:public-query:v1\x00"))
	mac.Write(binding)
	mac.Write([]byte{0})
	mac.Write([]byte(body))
	return mac.Sum(nil)
}

func readCursor(key string, binding []byte, token string, now time.Time) (queryCursor, error) {
	var pos queryCursor
	if len(token) > 4096 {
		return pos, ErrCursor
	}
	body, sig, ok := strings.Cut(token, ".")
	mac, err := base64.RawURLEncoding.Strict().DecodeString(sig)
	if !ok || err != nil || !hmac.Equal(mac, cursorMAC(key, binding, body)) {
		return pos, ErrCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil || json.Unmarshal(raw, &pos) != nil || pos.ID <= 0 || pos.Expires <= now.Unix() {
		return queryCursor{}, ErrCursor
	}
	return pos, nil
}

func metaobjectNode(id int64, typ, handle string) themerefs.DataNode {
	textID := strconv.FormatInt(id, 10)
	return themerefs.DataNode{Kind: "metaobject", ID: textID, System: map[string]any{"id": textID, "type": typ, "handle": handle, "url": ""}, Fields: map[string]themerefs.DataField{}}
}

// Query runs the root window, projection and requested count in one snapshot.
func (p Projection) Query(ctx context.Context, store uuid.UUID, in data.MetaobjectQuery) (*data.MetaobjectQueryResult, error) {
	if p.DB == nil || p.CursorKey == nil {
		return nil, errors.New("custom data projection unavailable")
	}
	if in.First < 1 || in.First > 50 || len(in.Select) > 20 || len(in.Select)*in.First > 200 {
		return nil, ErrQueryBudget
	}
	var referenceKeys []string
	referenceLeaves := map[string][]themerefs.DataStep{}
	for _, path := range in.Select {
		if len(path) < 1 || len(path) > 2 {
			return nil, ErrInvalidQuery
		}
		for _, step := range path {
			if step.After != "" || step.First != 0 || step.Namespace != "" {
				return nil, ErrInvalidQuery
			}
		}
		root := path[0]
		if len(path) == 2 && (root.OnType == "" || root.OnType == in.Type) {
			if len(referenceLeaves[root.Key]) == 0 {
				referenceKeys = append(referenceKeys, root.Key)
			}
			referenceLeaves[root.Key] = append(referenceLeaves[root.Key], path[1])
		}
	}
	if in.Sort == "" {
		in.Sort = "id"
	}
	// v2's base display name is the handle. Localized identity and alternate
	// market/language contexts are not accepted by this projection yet.
	byHandle := in.Sort == "handle" || in.Sort == "name"
	if in.Sort != "id" && !byHandle {
		return nil, ErrInvalidQuery
	}
	prefix := strings.ToLower(strings.TrimSpace(in.Query))
	key, now := p.CursorKey.Encode(), time.Now
	if p.Now != nil {
		now = p.Now
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out := data.MetaobjectQueryResult{Nodes: []themerefs.DataNode{}, Graph: themerefs.DataGraph{Version: 1, CachePolicy: "no-store", Roots: map[string]*string{}, Nodes: map[string]themerefs.DataNode{}}}
	err := pgx.BeginTxFunc(ctx, p.DB, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		stamp, err := q.PublicMetaobjectType(ctx, in.Type)
		if errors.Is(err, pgx.ErrNoRows) {
			if in.After != "" {
				return ErrCursor
			}
			return ErrTypeNotFound
		} else if err != nil {
			return err
		}
		if stamp == uuid.Nil {
			return errors.New("public metaobject projection stamp unavailable")
		}
		var referenceStamp string
		if len(referenceKeys) > 0 {
			refs, err := q.PublicMetaobjectReferenceStamps(ctx, sqlc.PublicMetaobjectReferenceStampsParams{Type: in.Type, Keys: referenceKeys})
			if err != nil {
				return err
			}
			for _, key := range refs.MixedKeys {
				for _, step := range referenceLeaves[key] {
					if step.OnType == "" {
						return ErrInvalidQuery
					}
				}
			}
			referenceStamp = refs.Stamp
		}
		// Keep the stamp in the signature, not in the browser's token. First
		// is a window size rather than a predicate so it may change on later pages.
		binding, err := json.Marshal(struct {
			Store              uuid.UUID
			Type, Prefix, Sort string
			Stamp              uuid.UUID
			Reverse, Total     bool
			Select             [][]themerefs.DataStep
			ReferenceStamp     string `json:",omitempty"`
		}{store, in.Type, prefix, in.Sort, stamp, in.Reverse, in.IncludeTotal, in.Select, referenceStamp})
		if err != nil {
			return err
		}
		var after queryCursor
		if in.After != "" {
			after, err = readCursor(key, binding, in.After, now())
			if err != nil {
				return err
			}
		}
		// Apply the database key limit before field projection, including the lookahead row.
		rows, err := q.PublicMetaobjectWindow(ctx, sqlc.PublicMetaobjectWindowParams{
			Type: in.Type, Prefix: prefix, ByHandle: byHandle, Reverse: in.Reverse,
			AfterID: after.ID, AfterHandle: after.Handle, WindowSize: int32(in.First + 1),
		})
		if err != nil {
			return err
		}
		out.PageInfo.HasNextPage = len(rows) > in.First
		if out.PageInfo.HasNextPage {
			rows = rows[:in.First]
		}
		if len(rows) > 0 {
			last := rows[len(rows)-1]
			pos := queryCursor{ID: last.ID, Expires: now().Add(time.Hour).Unix()}
			if byHandle {
				pos.Handle = last.Handle
			}
			raw, err := json.Marshal(pos)
			if err != nil {
				return err
			}
			body := base64.RawURLEncoding.EncodeToString(raw)
			cursor := body + "." + base64.RawURLEncoding.EncodeToString(cursorMAC(key, binding, body))
			out.PageInfo.EndCursor = &cursor
		}
		ids := make([]int64, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, row.ID)
			node := metaobjectNode(row.ID, in.Type, row.Handle)
			var fields map[string]string
			if err = json.Unmarshal(row.Fields, &fields); err != nil {
				return err
			}
			for _, path := range in.Select {
				step := path[0]
				if value, ok := fields[step.Key]; len(path) == 1 && ok && (step.OnType == "" || step.OnType == in.Type) {
					node.Fields[step.Key] = themerefs.DataField{Type: "single_line_text_field", Value: value}
				}
			}
			out.Nodes = append(out.Nodes, node)
			key := themerefs.ResourceKey(node.Kind, node.ID)
			out.Graph.Nodes[key] = node
			if len(in.Select) > 0 {
				out.Graph.Roots[key] = &key
			}
		}
		if len(ids) > 0 && len(referenceKeys) > 0 {
			references, err := q.PublicMetaobjectSingleReferences(ctx, sqlc.PublicMetaobjectSingleReferencesParams{Type: in.Type, Entries: ids, Keys: referenceKeys})
			if err != nil {
				return err
			}
			for _, edge := range references {
				var fields map[string]string
				if err = json.Unmarshal(edge.TargetFields, &fields); err != nil {
					return err
				}
				targetKey := themerefs.ResourceKey("metaobject", strconv.FormatInt(edge.TargetID, 10))
				target, exists := out.Graph.Nodes[targetKey]
				if !exists {
					target = metaobjectNode(edge.TargetID, edge.TargetType, edge.TargetHandle)
				}
				matched := false
				for _, step := range referenceLeaves[edge.Key] {
					if step.OnType == "" || step.OnType == edge.TargetType {
						matched = true
						if value, ok := fields[step.Key]; ok {
							target.Fields[step.Key] = themerefs.DataField{Type: "single_line_text_field", Value: value}
						}
					}
				}
				if matched {
					out.Graph.Nodes[targetKey] = target
					root := out.Graph.Nodes[themerefs.ResourceKey("metaobject", strconv.FormatInt(edge.EntryID, 10))]
					root.Fields[edge.Key] = themerefs.DataField{Type: edge.ValueType, Value: themerefs.Ref{Kind: target.Kind, ID: target.ID}}
				}
			}
		}
		if in.IncludeTotal {
			count, err := q.CountPublicMetaobjects(ctx, sqlc.CountPublicMetaobjectsParams{Type: in.Type, Prefix: prefix})
			if err != nil {
				return err
			}
			total := int(count)
			out.Total = &total
		}
		raw, err := json.Marshal(out)
		if len(raw) > 2<<20 {
			return ErrQueryBudget
		}
		return err
	})
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() != nil {
		return nil, ErrQueryBudget
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}
