package support

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	model "tabcommerce.io/domain/support"
	platformhttp "tabcommerce.io/platform/http"
	"tabcommerce.io/platform/supportfiles"
)

func send(s *model.Service, clientKey func(*http.Request) string) func(http.ResponseWriter, *http.Request, *http.Cookie) {
	// Bound the memory held by untrusted image decodes, even across many clients.
	slot := make(chan struct{}, 1)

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
				Origin *model.Origin `json:"origin"`
				Order  string        `json:"order_id"`
				Text   string        `json:"text"`
				Key    string        `json:"idempotency_key"`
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
			in.Origin, in.Text, in.IdempotencyKey = input.Origin, input.Text, input.Key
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
		session := r.Context().Value(sessionKey{}).(visitorSession)
		prefix := session.sendPrefix(c.Value)
		if suffix, ok := strings.CutPrefix(in.IdempotencyKey, prefix); !ok || suffix == "" {
			platformhttp.WriteError(w, http.StatusPreconditionFailed, "support_session_changed", "Reload the conversation before composing a new message.")
			return
		}
		in.CustomerID = session.customer
		out, err := s.Send(r.Context(), c.Value, in)
		respond(w, prefix, out, err)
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
	limits := map[string]int64{"origin": 512, "order_id": 19, "text": 8192, "idempotency_key": 96, "file": supportfiles.MaxBytes}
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
		case "origin":
			d := json.NewDecoder(bytes.NewReader(data))
			d.DisallowUnknownFields()
			if d.Decode(&in.Origin) != nil || in.Origin == nil || d.Decode(new(any)) != io.EOF {
				return in, model.ErrInvalid
			}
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
