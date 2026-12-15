# Options, specifications and filters

Applies to: Both

A product can say two kinds of things about itself, and Merqa keeps them apart:

- **Options** are what the customer chooses, such as size and color. Each combination is a **variant** with its own price, stock and SKU.
- **Specifications** are facts to read, such as material or country of origin. They never change the price and make no variants.

Either can be a filter on your collection and search pages.

## Options and variants

1. Open the product in Products. Under **Variants**, choose **Add options like size or color**, name the option and add its values.
2. Choose **Add another option** for a second and third one.
3. Save. A new product gets a variant for every combination.

When you add an option to a product that already has variants, the variants stay and take the option's first value. When you add a value, or an option with several values, some combinations have no variant yet: choose **Add missing variants** (the button shows how many). If all your variants have one price, the new ones get it too. If prices differ, the new ones have no price: set it before you sell them, because a customer cannot buy a variant without a price.

To rename an option or a value, open the option, change the text and save. The variants, their stock, their translations and past orders are not affected; orders keep the text they were placed with.

The limits are 3 options for a product, 100 values for an option and 2,048 variants for a product.

## Specifications

1. Open a product, go to **Specifications** and choose **Add specification**.
2. Give it a name, for example `Material`, and choose its type. Turn on **Use as a filter** if customers should be able to filter by it.
3. Type the value and save.

The specification is now there for every product; fill it in where it applies. On the product page of your store, the **Specifications** list shows each one that has a value. The list is part of the Base and Maison themes. If your store runs an older copy of a theme, go to Online Store › Themes and choose **Update**: Merqa adds an updated copy with your changes, and you publish it when you are happy with it.

A specification is a product metafield that the online store can read. Its settings are in Settings › Custom data: there you change the order of the list (**Order specifications**), take one off the list (**Show in specifications**), or close it to the online store altogether (**Online store access**).

## Filters on collection and search pages

Products › Search and discovery › Filters lists the filters your store shows, in the order it shows them.

1. Choose **Add filter** and select the ones you want: availability, price, brand, tag, any option your products have, and any specification that has **Use as a filter** turned on.
2. Move them into the order you want.
3. To show another title than the option's or specification's own name, choose **Edit label**. If your store has several languages, you can write the title for each one. A language you leave blank uses the translated name.
4. Save.

A customer who picks two values of one filter sees products with either; picking values in two filters narrows the list to products with both. With two option filters, such as size and color, one variant must have both.

A filter that no product on the page can use is not shown.

## Smart collections by specification

A smart collection fills itself. To collect everything made of linen:

1. Open Products › Collections and add a collection.
2. Choose **Use conditions instead**, then **Add another condition** › **Product metafields** › **Material**.
3. Choose **is equal to**, type `Linen` and save.

The collection holds every product whose specification matches and follows later changes by itself. The condition compares with the value as you typed it on the product, not with its translation.

## Translations

Markets › Translations has a list for each part:

| List | What it translates |
|---|---|
| **Option names** | `Size`, `Color` |
| **Option values** | `Small`, `Forest green` |
| **Metafield names** | The names of specifications: `Material` |
| **Metafield values** | What you typed in them: `Linen` |

A translated name is used on the product page, in the filters, in the cart and in checkout. An option belongs to its product, so translate it for each product that has it. A specification's name is translated once for the whole store.

Orders and the emails about them keep the text in your store's main language, so that you can read every order.

## If you upgraded from a version with attributes

Earlier versions kept options and descriptive attributes in one list. The upgrade sorts them for you and keeps every variant:

- Attributes that your variants use are now options.
- The others are now specifications, with their values and translations. One that was hidden on the product page has no access to the online store.
- Filters for options stay on, with your titles and order. A filter for a descriptive attribute is turned off: open the definition in Settings › Custom data, turn on **Use as a filter**, then add it again in Search and discovery.
- A product with more than three options keeps selling as it is, but you cannot add variants to it until you remove an option.
- Addresses with a filter in them have changed. If you linked to a filtered page from a menu or an ad, open the page, filter it again and copy the new address.
