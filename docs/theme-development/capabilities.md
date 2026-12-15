# Generated engine capabilities

Generated from the production Liquid/filter/tag registrations by scripts/release/theme-cli/docs.mjs. Run with --check to reject drift. This inventory lists registered names, not compatibility with another platform's complete API. Read README.md for resource and security limits.

- Development protocol: 1
- Page schema: 1
- Theme contract: 1

## Filters

`abs`, `append`, `asset_url`, `at_least`, `at_most`, `base64_decode`, `base64_encode`, `base64_url_safe_decode`, `base64_url_safe_encode`, `brightness_difference`, `camelcase`, `camelize`, `capitalize`, `ceil`, `color_brightness`, `color_contrast`, `color_darken`, `color_desaturate`, `color_difference`, `color_extract`, `color_lighten`, `color_mix`, `color_modify`, `color_saturate`, `color_to_hex`, `color_to_hsl`, `color_to_rgb`, `compact`, `concat`, `date`, `default`, `default_errors`, `default_pagination`, `divided_by`, `downcase`, `escape`, `escape_once`, `external_video_tag`, `external_video_url`, `file_img_url`, `file_url`, `find`, `find_index`, `first`, `floor`, `font_face`, `font_modify`, `font_url`, `format_address`, `format_code`, `handle`, `handleize`, `has`, `highlight`, `hmac_sha1`, `hmac_sha256`, `image_tag`, `image_url`, `img_tag`, `img_url`, `inline_asset_content`, `inspect`, `join`, `json`, `last`, `link_to`, `lstrip`, `map`, `md5`, `media_tag`, `metafield_tag`, `metafield_text`, `minus`, `modulo`, `money`, `money_amount`, `money_with_currency`, `money_without_currency`, `money_without_trailing_zeros`, `newline_to_br`, `placeholder_svg_tag`, `pluralize`, `plus`, `preload_tag`, `prepend`, `reject`, `remove`, `remove_first`, `remove_last`, `replace`, `replace_first`, `reverse`, `round`, `rstrip`, `script_tag`, `sha1`, `sha256`, `size`, `slice`, `sort`, `sort_by`, `sort_natural`, `split`, `strip`, `strip_html`, `strip_newlines`, `structured_data`, `stylesheet_tag`, `sum`, `t`, `time_tag`, `times`, `truncate`, `truncatewords`, `type`, `uniq`, `unit_price_with_measurement`, `upcase`, `url_decode`, `url_encode`, `url_escape`, `url_for_type`, `url_for_vendor`, `url_param_escape`, `video_tag`, `weight_with_unit`, `where`, `within`

## Tags and blocks

`assign`, `break`, `capture`, `case`, `comment`, `content_for`, `continue`, `cycle`, `decrement`, `doc`, `echo`, `for`, `form`, `if`, `include`, `increment`, `javascript`, `layout`, `liquid`, `paginate`, `raw`, `render`, `schema`, `section`, `sections`, `style`, `stylesheet`, `tablerow`, `unless`

`{% section 'name' %}` renders `sections/name.liquid` with its schema defaults and the standard wrapper. Schema blocks are parsed as theme metadata. Tags may require route-specific objects, schema or saved resource references. Money uses minor units, translation uses locale fallback, and Custom Data requires a finite preloaded projection. Unsupported dynamic lookups and arbitrary network access remain rejected; block trees are limited to 8 levels and 50 blocks per section. Use the starter and check output for exact argument/schema behavior.
