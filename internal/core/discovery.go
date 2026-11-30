package core

import (
	"context"
	"encoding/json"
	"math/bits"

	"github.com/matheus3301/kb/internal/api"
)

const discoveryTerms = 6
const discoveryCandidates = 3

func discoveryStopword(term string) bool {
	switch term {
	case "a", "an", "the", "and", "or", "to", "of", "for", "in", "on", "at", "by", "with", "from", "is", "are", "was", "be", "can", "do", "does", "how", "what", "where", "when", "which", "please", "i", "me", "my", "we", "our", "this", "that", "it",
		"qual", "quais", "como", "quando", "onde", "que", "é", "e", "o", "os", "as", "um", "uma", "de", "da", "dos", "das", "no", "na", "nos", "nas", "neste", "nesta", "para", "por", "com", "ao", "seu", "sua":
		return true
	}
	return false
}

func (s *Store) discoverContext(ctx context.Context, snap api.Snapshot, query string, filters api.Filters, budget int) (api.ContextResult, error) {
	out := emptyContext(snap.Generation)
	out.Discovery = &api.ContextDiscovery{Candidates: []api.ContextCandidate{}, Degraded: snap.Degraded}
	var selected [discoveryTerms]string
	terms := selected[:0]
	for _, term := range tokens(query, s.config.Search.AccentFolding) {
		if discoveryStopword(term) || contains(terms, term) {
			continue
		}
		if len(terms) == len(selected) {
			out.Discovery.TermLimitReached, out.Truncated = true, true
			break
		}
		terms = append(terms, term)
	}
	if len(terms) < 2 {
		return out, ctx.Err()
	}
	index, err := s.lexical(ctx, snap)
	if err != nil {
		return api.ContextResult{}, err
	}
	var lists [discoveryTerms][]posting
	for i, term := range terms {
		if entry := index.terms[term]; entry != nil {
			lists[i] = entry.postings
		}
	}
	// Postings are in snapshot (path) order. Merge at most six lists and keep
	// only the best three candidates, without collecting or sorting the union.
	type rank struct {
		doc    int
		mask   uint8
		review bool
	}
	var top [discoveryCandidates]rank
	used, total := 0, 0
	for {
		if err := ctx.Err(); err != nil {
			return api.ContextResult{}, err
		}
		doc := len(snap.Notes)
		active := 0
		for _, list := range lists[:len(terms)] {
			if len(list) != 0 {
				active++
				doc = min(doc, list[0].doc)
			}
		}
		if active < 2 {
			break
		}
		var mask uint8
		for i, list := range lists[:len(terms)] {
			if len(list) != 0 && list[0].doc == doc {
				mask |= 1 << i
				lists[i] = list[1:]
			}
		}
		coverage := bits.OnesCount8(mask)
		note := snap.Notes[doc]
		if coverage < 2 || !matches(note, filters, s.config) {
			continue
		}
		total++
		review := note.Stale || note.BasisOutdated || note.Status == "deprecated" || note.PARA == "archive"
		at := 0
		for ; at < used; at++ {
			other := top[at]
			cover := bits.OnesCount8(other.mask)
			if coverage > cover || coverage == cover && !review && other.review {
				break
			}
		}
		if at < len(top) {
			used = min(used+1, len(top))
			copy(top[at+1:used], top[at:used-1])
			top[at] = rank{doc, mask, review}
		}
	}
	consumed := 0
	for _, ranked := range top[:used] {
		note := snap.Notes[ranked.doc]
		matched := make([]string, 0, bits.OnesCount8(ranked.mask))
		for i, term := range terms {
			if ranked.mask&(1<<i) != 0 {
				matched = append(matched, term)
			}
		}
		candidate := api.ContextCandidate{Path: note.Path, Revision: note.Revision, MatchedTerms: matched, Status: note.Status, Trust: note.Trust, Stale: note.Stale, BasisOutdated: note.BasisOutdated}
		encoded, err := json.Marshal(candidate)
		if err != nil {
			return api.ContextResult{}, err
		}
		next := consumed + len(encoded) + 1 // Comma between cards, or opening bracket.
		if next+1 > budget {                // Closing bracket.
			break
		}
		consumed = next
		out.Discovery.Candidates = append(out.Discovery.Candidates, candidate)
	}
	if consumed != 0 {
		out.EstimatedTokens = (consumed + 1 + 3) / 4
	}
	out.Omitted = total - len(out.Discovery.Candidates)
	out.Truncated = out.Truncated || out.Omitted != 0
	return out, nil
}
