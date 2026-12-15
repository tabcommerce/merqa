package data

import (
	themerefs "tabcommerce.io/themeproto/refs"
)

type MetaobjectQuery struct {
	Type         string                 `json:"type"`
	First        int                    `json:"first,omitempty"`
	After        string                 `json:"after,omitempty"`
	Query        string                 `json:"query,omitempty"`
	Sort         string                 `json:"sort,omitempty"`
	Reverse      bool                   `json:"reverse,omitempty"`
	IncludeTotal bool                   `json:"include_total,omitempty"`
	Select       [][]themerefs.DataStep `json:"select"`
}
type MetaobjectPageInfo struct {
	HasNextPage bool    `json:"has_next_page"`
	EndCursor   *string `json:"end_cursor"`
}
type MetaobjectQueryResult struct {
	Nodes    []themerefs.DataNode `json:"nodes"`
	PageInfo MetaobjectPageInfo   `json:"page_info"`
	Total    *int                 `json:"total,omitempty"`
	Graph    themerefs.DataGraph  `json:"graph"`
}
