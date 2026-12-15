package storefronturls

import "tabcommerce.io/domain/storefront/redirectpath"

func redirectPath(raw string) (string, bool) { return redirectpath.Path(raw) }

func redirectTarget(raw string) (string, string, bool) { return redirectpath.Target(raw) }
