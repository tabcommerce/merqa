# Reuse product content with metaobjects

Applies to: Both

Use a metaobject for shared care instructions or a size chart. You choose the
field names. A single entry can supply every product using the same template.

1. Under **Settings → Custom data → Metaobject definitions**, add a type such as
   `fit_notes` with a name and a rich text field called `copy`. Grant storefront
   access to the type and the fields you want to show.
2. Under **Content → Metaobjects**, create an entry, add the text or table and
   mark it **Active**.
3. In an unpublished theme, open the product template and add a **Text** block
   to **Product information**.
4. Select **Connect dynamic source → Metaobject**, then choose the definition,
   entry and rich text field.
5. Save and preview. Edit the entry once to update all pages that use it.

For different content per product, create a product metafield of type metaobject
reference. Connect **Current product → your reference → your content field**.
Do not rely on alternate product template assignments for this workflow.

## Saved binding

Replace `20` with your entry ID.

```json
{
  "type": "text",
  "settings": {
    "text": {
      "kind": "custom_data",
      "version": 1,
      "root": { "kind": "metaobject", "id": "20" },
      "path": [{ "key": "copy" }],
      "fallback": ""
    }
  }
}
```

## Visibility and layout

The Text block displays rich text and tables. Implement tabs or collapsible rows
in the theme. Only active public entries and fields are visible. Drafts, deletions
and withdrawn access suppress the fallback as well. Dynamic sources use bounded
projections and `no-store`. Updating the server leaves saved themes unchanged.
