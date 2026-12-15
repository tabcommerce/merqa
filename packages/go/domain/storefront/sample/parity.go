package sample

// Case describes semantic expectations used by both actual service adapters.
// These are fixed fixture outcomes, not values computed by the renderer under test.
type Case struct {
	Path, Template, Text string
	Status               int
}

func Cases() []Case {
	return []Case{
		{"/", "index", "", 200},
		{"/products/sample-shirt", "product", "Sample shirt", 200},
		{"/collections/all", "collection", "Sample collection", 200},
		{"/product-category/sample/", "404", "", 404},
		{"/collections/sample", "collection", "Sample collection", 200},
		{"/search?q=shirt", "search", "Sample shirt", 200},
		{"/pages/about", "page", "About the sample store", 200},
		{"/blogs/journal", "blog", "Sample journal", 200},
		{"/blogs/journal/sample-story", "article", "Sample story", 200},
		{"/missing/", "404", "", 404},
		{"/fr/products/sample-shirt", "product", "Sample shirt", 200},
	}
}
