package pricing

func claimUnits(take, eligible []int64, need int64) {
	for i, n := range eligible {
		v := min(need, n-take[i])
		take[i] += v
		need -= v
	}
}

func (s *actionState) values(take []int64) []int64 {
	values := make([]int64, len(take))
	for i, n := range take {
		if n > 0 {
			values[i], _ = scaled(s.available[i], n, s.units[i])
		}
	}
	return values
}
