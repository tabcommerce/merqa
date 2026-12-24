package support

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"time"

	model "tabcommerce.io/domain/support"
	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/platform/supportfiles"
)

// The single upload slot serializes access to this per-store process budget.
// Count retries as well as first attempts, even if the upload later fails.
type uploadBudget struct {
	reset time.Time
	used  int64
}

func (b *uploadBudget) reserve(now time.Time, n int64) int {
	if !now.Before(b.reset) {
		b.reset = now.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
		b.used = 0
	}
	if n > 512<<20-b.used {
		return int((b.reset.Sub(now) + time.Second - 1) / time.Second)
	}
	b.used += n
	return 0
}

func send(s *model.Service, clientKey func(*http.Request) string) func(http.ResponseWriter, *http.Request, *http.Cookie) {
	// Bound the memory held by untrusted image decodes, even across many clients.
	slot := make(chan struct{}, 1)
	var budget uploadBudget
	uploads := platformhttp.WindowLimiter{Limit: 6, Window: time.Minute}
	return func(w http.ResponseWriter, r *http.Request, c *http.Cookie) {
		media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		var in model.Command
		var err error
		switch media {
		case "application/json":
			const maxJSON = 64 << 10
			if r.ContentLength > maxJSON {
				tooLarge(w)
				return
			}
			var input struct {
				Order string `json:"order_id"`
				Text  string `json:"text"`
				Key   string `json:"idempotency_key"`
			}
			decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxJSON))
			decoder.DisallowUnknownFields()
			if err = decoder.Decode(&input); err == nil {
				if err = decoder.Decode(new(any)); err == io.EOF {
					err = nil
				} else if err == nil {
					err = model.ErrInvalid
				}
			}
			if err == nil && input.Order != "" {
				in.OrderID, err = parseOrder(input.Order)
			}
			in.Text, in.IdempotencyKey = input.Text, input.Key
		case "multipart/form-data":
			if !uploads.Allow(clientKey(r), time.Now()) {
				limited(w)
				return
			}
			select {
			case slot <- struct{}{}:
				defer func() { <-slot }()
			default:
				limited(w)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, supportfiles.MaxBytes+32<<10)
			in, err = attachment(r)
			if err == nil {
				if seconds := budget.reserve(time.Now(), int64(len(in.Data))); seconds > 0 {
					w.Header().Set("Retry-After", strconv.Itoa(seconds))
					platformhttp.WriteError(w, 429, "rate_limited", "Daily upload limit reached. You can still send a text message.")
					return
				}
			}
		default:
			platformhttp.WriteError(w, 415, "unsupported_media_type", "Expected JSON or multipart form data.")
			return
		}
		if err != nil {
			var large *http.MaxBytesError
			if errors.As(err, &large) {
				tooLarge(w)
			} else {
				fail(w, model.ErrInvalid)
			}
			return
		}
		in.CustomerID, _ = r.Context().Value(customerKey{}).(int64)
		out, err := s.Send(r.Context(), c.Value, in)
		respond(w, out, err)
	}
}

func parseOrder(v string) (int64, error) {
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id < 1 || strconv.FormatInt(id, 10) != v {
		return 0, model.ErrInvalid
	}
	return id, nil
}
func tooLarge(w http.ResponseWriter) {
	platformhttp.WriteError(w, 413, "support_message_too_large", "Support message exceeds the upload limit.")
}

// Read directly from the bounded request. Do not spool private files to a
// temporary directory or accept URL parameters in place of form fields.
func attachment(r *http.Request) (model.Command, error) {
	var in model.Command
	reader, err := r.MultipartReader()
	if err != nil {
		return in, err
	}
	limits := map[string]int64{"order_id": 19, "text": 8192, "idempotency_key": 96, "file": supportfiles.MaxBytes}
	for {
		p, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return in, err
		}
		field := p.FormName()
		n, ok := limits[field]
		if !ok || (field == "file") != (p.FileName() != "") {
			return in, model.ErrInvalid
		}
		delete(limits, field)
		data, err := io.ReadAll(io.LimitReader(p, n+1))
		if err != nil {
			return in, err
		}
		if int64(len(data)) > n {
			return in, &http.MaxBytesError{Limit: n}
		}
		switch field {
		case "order_id":
			id, e := parseOrder(string(data))
			if e != nil {
				return in, e
			}
			in.OrderID = id
		case "text":
			in.Text = string(data)
		case "idempotency_key":
			in.IdempotencyKey = string(data)
		case "file":
			in.Name, in.Data = p.FileName(), data
		}
	}
	if len(in.Data) == 0 {
		return in, model.ErrInvalid
	}
	return in, nil
}
