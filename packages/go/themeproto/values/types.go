// Package values contains data sent to a theme worker. Liquid behavior belongs to the worker.
package values

type Bindings map[string]any
type Image map[string]any
type Color map[string]any
type Font map[string]any
type Metafield map[string]any
type OptionValue map[string]any
type SafeHTML string
type PagedArray []any
