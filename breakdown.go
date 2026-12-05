package main

// Nil counts represent details that were unavailable across all contributing records.
type UsageBreakdown struct {
	Input    *int64 `json:",omitempty"`
	Cached   *int64 `json:",omitempty"`
	Uncached *int64 `json:",omitempty"`
	Output   *int64 `json:",omitempty"`
	Thinking *int64 `json:",omitempty"`
	Response *int64 `json:",omitempty"`
	Unsplit  int64  `json:",omitempty"`
	Partial  bool
}

func (b *UsageBreakdown) add(e Event) {
	u := e.Usage
	input, output := tokenCount(u.Input), tokenCount(u.Output)
	cached, thinking := tokenSubset(u.Cached, input), tokenSubset(u.Reason, output)
	if input == nil {
		cached = nil
	}
	total, hasTotal := u.amount()
	remaining := total
	if cached != nil {
		remaining -= *input
	}
	if hasTotal && (remaining < 0 || output != nil && *output > remaining) {
		b.Unsplit += max(total, 0)
		b.Partial = true
		return
	}
	if output != nil {
		remaining -= *output
	}
	b.Unsplit += max(remaining, 0)
	b.addCount(&b.Input, input)
	b.addCount(&b.Cached, cached)
	b.addCount(&b.Uncached, tokenDifference(input, cached))
	b.addCount(&b.Output, output)
	b.addCount(&b.Thinking, thinking)
	b.addCount(&b.Response, tokenDifference(output, thinking))
	if remaining > 0 || input != nil && output != nil && u.Total != nil && *u.Total != *input+*output {
		b.Partial = true
	}
}

// Each component must be known and the three components must reconcile.
type tokenParts [3]int64

func (u Usage) parts() (tokenParts, bool) {
	input, output := tokenCount(u.Input), tokenCount(u.Output)
	cached := tokenSubset(u.Cached, input)
	total, ok := u.amount()
	if input == nil || output == nil || cached == nil || !ok || total < *input || total-*input != *output {
		return tokenParts{}, false
	}
	return tokenParts{*cached, *input - *cached, *output}, true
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
