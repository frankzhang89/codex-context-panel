package main

// Nil counts represent details that were unavailable across all contributing records.
type UsageBreakdown struct {
	Input    *int64 `json:",omitempty"`
	Cached   *int64 `json:",omitempty"`
	Uncached *int64 `json:",omitempty"`
	Output   *int64 `json:",omitempty"`
	Thinking *int64 `json:",omitempty"`
	Response *int64 `json:",omitempty"`
	Partial  bool
}

func (b *UsageBreakdown) add(e Event) {
	if e.Kind != "response" {
		// Opening balances and residuals contribute to the total only.
		b.Partial = true
		return
	}
	u := e.Usage
	input, output := tokenCount(u.Input), tokenCount(u.Output)
	cached, thinking := tokenSubset(u.Cached, input), tokenSubset(u.Reason, output)
	b.addCount(&b.Input, input)
	b.addCount(&b.Cached, cached)
	b.addCount(&b.Uncached, tokenDifference(input, cached))
	b.addCount(&b.Output, output)
	b.addCount(&b.Thinking, thinking)
	b.addCount(&b.Response, tokenDifference(output, thinking))
	if input != nil && output != nil && u.Total != nil && *u.Total != *input+*output {
		b.Partial = true
	}
}

func (b *UsageBreakdown) addCount(sum **int64, count *int64) {
	if count == nil {
		b.Partial = true
		return
	}
	if *sum == nil {
		*sum = new(int64)
	}
	**sum += *count
}

func tokenCount(n *int64) *int64 {
	if n == nil || *n < 0 {
		return nil
	}
	return n
}

func tokenSubset(n, total *int64) *int64 {
	n = tokenCount(n)
	if n != nil && total != nil && *n > *total {
		return nil
	}
	return n
}

func tokenDifference(total, part *int64) *int64 {
	if total == nil || part == nil {
		return nil
	}
	n := *total - *part
	return &n
}
