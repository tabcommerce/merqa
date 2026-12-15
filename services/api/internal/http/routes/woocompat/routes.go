package woocompat

import (
	"strconv"
	"strings"
)

const Prefix = "/wp-json/wc/v3/"

type route struct {
	operation, scope string
	id, vid          int64
}

func lookup(method, path string) route {
	tail, ok := strings.CutPrefix(path, Prefix)
	if !ok {
		return route{}
	}
	parts := strings.Split(strings.TrimSuffix(tail, "/"), "/")
	if len(parts) > 4 {
		return route{}
	}
	r := route{}
	pattern := parts[0]
	if len(parts) >= 2 {
		n, e := strconv.ParseInt(parts[1], 10, 64)
		if e != nil || n <= 0 {
			return route{}
		}
		r.id = n
		pattern += "/id"
	}
	if len(parts) >= 3 {
		pattern += "/" + parts[2]
	}
	if len(parts) == 4 {
		n, e := strconv.ParseInt(parts[3], 10, 64)
		if e != nil || n <= 0 {
			return route{}
		}
		r.vid = n
		pattern += "/vid"
	}
	r.operation = method + " " + pattern
	switch r.operation {
	case "GET orders", "GET orders/id", "GET orders/id/shipment-trackings":
		r.scope = "orders.read"
	case "PUT orders/id", "POST orders/id/notes":
		r.scope = "orders.write"
	case "POST orders/id/shipment-trackings":
		r.scope = "shipments.write"
	case "GET products", "GET products/id", "GET products/id/variations", "PUT products/id", "PUT products/id/variations/vid":
		r.scope = "products.read"
	default:
		return route{}
	}
	return r
}
