package core

import (
	"encoding/json"
	"slices"
)

const reviewByteLimit = "json_bytes"

// Fit complete dependent records, keeping source headers and their direct
// evidence together. A depth-ordered prefix preserves visible parent paths.
// Measure each compact record once, including JSON escaping and separators.
func (b *healthReviewBuilder) capJSON() {
	r := &b.result
	empty := *r
	empty.Sources, empty.TemporalReview, empty.ObservationGaps = r.Sources[:0], r.TemporalReview[:0], r.ObservationGaps[:0]
	empty.Completion.OutputComplete = false
	empty.Completion.Reasons = append(slices.Clone(r.Completion.Reasons), reviewByteLimit)
	remaining := r.Limits.JSONBytes - reviewJSONSize(empty)

	sources := r.Sources[:0]
	for _, group := range r.Sources {
		header := group
		header.Direct, header.Indirect = group.Direct[:0], group.Indirect[:0]
		left := remaining - reviewJSONSize(header) - jsonComma(len(sources))
		direct := fitReviewRecords(group.Direct, &left)
		if len(direct) == 0 {
			break
		}
		indirect := group.Indirect[:0]
		if len(direct) == len(group.Direct) {
			indirect = fitReviewRecords(group.Indirect, &left)
		}
		sources = append(sources, header)
		sources[len(sources)-1].Direct, sources[len(sources)-1].Indirect = direct, indirect
		remaining = left
		if len(direct) != len(group.Direct) || len(indirect) != len(group.Indirect) {
			b.truncate(reviewByteLimit, false, true)
			break
		}
	}
	expiry := fitReviewRecords(r.TemporalReview, &remaining)
	gaps := fitReviewRecords(r.ObservationGaps, &remaining)
	if len(sources) != len(r.Sources) || len(expiry) != len(r.TemporalReview) || len(gaps) != len(r.ObservationGaps) {
		b.truncate(reviewByteLimit, false, true)
	}
	r.Sources, r.TemporalReview, r.ObservationGaps = sources, expiry, gaps
}

func fitReviewRecords[T any](items []T, remaining *int) []T {
	for i := range items {
		if *remaining <= 0 {
			return items[:i]
		}
		size := reviewJSONSize(items[i]) + jsonComma(i)
		if size > *remaining {
			return items[:i]
		}
		*remaining -= size
	}
	return items
}

func jsonComma(index int) int {
	if index > 0 {
		return 1
	}
	return 0
}

func reviewJSONSize(value any) int {
	// Review DTOs contain only JSON primitives, slices and structs.
	raw, _ := json.Marshal(value)
	return len(raw)
}
