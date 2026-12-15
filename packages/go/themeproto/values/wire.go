package values

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"time"
)

// A tagged tree preserves Liquid drops and exact numeric strings across the
// process boundary. Tags are protocol structure, never merchant map keys.
type WireValue struct {
	Kind   string               `json:"kind"`
	Scalar string               `json:"scalar,omitempty"`
	Map    map[string]WireValue `json:"map,omitempty"`
	List   []WireValue          `json:"list,omitempty"`
}

// Drop lets a renderer supply its own named map types without exporting Liquid methods.
type Drop interface{ WireData() any }
type DropFactory func(any) any

func Encode(v any) (WireValue, error)    { return (&valueBudget{}).encode(v, 0) }
func (w WireValue) Decode() (any, error) { return w.DecodeWith(nil) }
func (w WireValue) DecodeWith(factory DropFactory) (any, error) {
	return w.decode(0, &valueBudget{factory: factory})
}

type valueBudget struct {
	factory      DropFactory
	nodes, bytes int
}

func (b *valueBudget) encode(v any, depth int) (WireValue, error) {
	b.nodes++
	if depth > 64 || b.nodes > 200000 || b.bytes > 16<<20 {
		return WireValue{}, fmt.Errorf("worker bindings exceed budget")
	}
	w := WireValue{}
	if v == nil {
		w.Kind = "nil"
		return w, nil
	}
	if d, ok := v.(Drop); ok {
		v = d.WireData()
	}
	switch x := v.(type) {
	case Image:
		w.Kind = "image"
	case Color:
		w.Kind = "color"
	case Font:
		w.Kind = "font"
	case OptionValue:
		w.Kind = "option"
	case Metafield:
		w.Kind = "metafield"
	case SafeHTML:
		w.Kind = "safe"
		w.Scalar = string(x)
		b.bytes += len(w.Scalar)
		if b.bytes > 16<<20 {
			return WireValue{}, fmt.Errorf("worker bindings exceed budget")
		}
		return w, nil
	case PagedArray:
		list, err := b.encode([]interface{}(x), depth)
		list.Kind = "paged"
		return list, err
	case json.Number:
		b.bytes += len(x)
		if b.bytes > 16<<20 || !validNumber(string(x)) {
			return WireValue{}, fmt.Errorf("worker number invalid or too large")
		}
		w.Kind = "number"
		w.Scalar = string(x)
		return w, nil
	case time.Time:
		w.Kind = "time"
		w.Scalar = x.Format(time.RFC3339Nano)
		return w, nil
	}
	r := reflect.ValueOf(v)
	switch r.Kind() {
	case reflect.String:
		w.Kind = "string"
		w.Scalar = r.String()
		b.bytes += len(w.Scalar)
	case reflect.Bool:
		w.Kind = "bool"
		w.Scalar = strconv.FormatBool(r.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		w.Kind = "int"
		w.Scalar = strconv.FormatInt(r.Int(), 10)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		w.Kind = "uint"
		w.Scalar = strconv.FormatUint(r.Uint(), 10)
	case reflect.Float32, reflect.Float64:
		w.Kind = "float"
		w.Scalar = strconv.FormatFloat(r.Float(), 'g', -1, 64)
	case reflect.Map:
		if r.Type().Key().Kind() != reflect.String {
			return w, fmt.Errorf("worker map key is not a string")
		}
		if w.Kind == "" {
			w.Kind = "map"
		}
		w.Map = map[string]WireValue{}
		iter := r.MapRange()
		for iter.Next() {
			key := iter.Key().String()
			b.bytes += len(key)
			value, err := b.encode(iter.Value().Interface(), depth+1)
			if err != nil {
				return w, err
			}
			w.Map[key] = value
		}
	case reflect.Slice, reflect.Array:
		w.Kind = "list"
		if r.Len() > 200000-b.nodes {
			return w, fmt.Errorf("worker bindings exceed budget")
		}
		w.List = make([]WireValue, 0, r.Len())
		for i := 0; i < r.Len(); i++ {
			value, err := b.encode(r.Index(i).Interface(), depth+1)
			if err != nil {
				return w, err
			}
			w.List = append(w.List, value)
		}
	default:
		return w, fmt.Errorf("worker binding type unsupported")
	}
	if b.bytes > 16<<20 {
		return w, fmt.Errorf("worker bindings exceed budget")
	}
	return w, nil
}
func validNumber(s string) bool {
	if s == "" {
		return false
	}
	_, err := json.Marshal(json.Number(s))
	return err == nil
}

func (w WireValue) decode(depth int, b *valueBudget) (any, error) {
	b.nodes++
	b.bytes += len(w.Scalar)
	if depth > 64 || b.nodes > 200000 || b.bytes > 16<<20 {
		return nil, fmt.Errorf("worker bindings exceed budget")
	}
	switch w.Kind {
	case "nil":
		return nil, nil
	case "string":
		return w.Scalar, nil
	case "safe":
		return SafeHTML(w.Scalar), nil
	case "bool":
		return strconv.ParseBool(w.Scalar)
	// Integers come back as the int the host bound, so a worker render reads
	// the same values as an in-process one.
	case "int":
		n, err := strconv.ParseInt(w.Scalar, 10, 64)
		if err != nil || n < math.MinInt || n > math.MaxInt {
			return n, err
		}
		return int(n), nil
	case "uint":
		n, err := strconv.ParseUint(w.Scalar, 10, 64)
		if err != nil || n > math.MaxInt {
			return n, err
		}
		return int(n), nil
	case "float":
		return strconv.ParseFloat(w.Scalar, 64)
	case "number":
		if !validNumber(w.Scalar) {
			return nil, fmt.Errorf("worker number invalid")
		}
		return json.Number(w.Scalar), nil
	case "time":
		return time.Parse(time.RFC3339Nano, w.Scalar)
	case "list", "paged":
		list := make([]any, 0, len(w.List))
		for _, item := range w.List {
			value, err := item.decode(depth+1, b)
			if err != nil {
				return nil, err
			}
			list = append(list, value)
		}
		if w.Kind == "paged" {
			return PagedArray(list), nil
		}
		return list, nil
	case "map", "image", "color", "font", "option", "metafield":
		m := map[string]any{}
		for key, item := range w.Map {
			b.bytes += len(key)
			value, err := item.decode(depth+1, b)
			if err != nil {
				return nil, err
			}
			m[key] = value
		}
		wrap := func(v any) any {
			if b.factory != nil {
				return b.factory(v)
			}
			return v
		}
		switch w.Kind {
		case "image":
			return wrap(Image(m)), nil
		case "color":
			return wrap(Color(m)), nil
		case "font":
			return wrap(Font(m)), nil
		case "option":
			return wrap(OptionValue(m)), nil
		case "metafield":
			return wrap(Metafield(m)), nil
		}
		return m, nil
	default:
		return nil, fmt.Errorf("worker binding kind unsupported")
	}
}
