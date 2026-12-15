package index

import (
	"fmt"
	"sort"

	"github.com/genesisdb-io/genesisdb/v2/packages/core"
)

// Tag lookups. Every tag of an event has one posting in the event-tags
// category, in the shard core.TagShardNumber selects. Postings carry the
// exact token, so a token that shares a shard or a prefix with another
// ("course:2" and "course:20") never matches it.

// errTagsUnsupported reports a tag lookup on an index without the tag
// category, which only directories in the legacy storage format have. They
// cannot hold tagged events, but an empty answer would still be a guess. It
// is not a corruption error: a rebuild would not add the category.
var errTagsUnsupported = fmt.Errorf("%w: tag lookups need the current storage format", core.ErrUnsupportedStorageFormat)

// collectTagLocations returns the postings of every token, keyed by record
// location. Each shard is scanned once.
func (index *Index) collectTagLocations(snapshot *Snapshot, tokens []string) (map[core.RecordLocation]*Posting, error) {
	if !index.paths.hasCategory(categoryEventTags) {
		return nil, errTagsUnsupported
	}
	tokensByShard := map[int]map[string]struct{}{}
	for _, token := range tokens {
		shard := core.TagShardNumber(token)
		if tokensByShard[shard] == nil {
			tokensByShard[shard] = map[string]struct{}{}
		}
		tokensByShard[shard][token] = struct{}{}
	}
	shards := make([]int, 0, len(tokensByShard))
	for shard := range tokensByShard {
		shards = append(shards, shard)
	}
	sort.Ints(shards)
	found := map[core.RecordLocation]*Posting{}
	for _, shard := range shards {
		wanted := tokensByShard[shard]
		shardTokens := make([]string, 0, len(wanted))
		for token := range wanted {
			shardTokens = append(shardTokens, token)
		}
		err := index.scanShard(snapshot, index.paths.shard(categoryEventTags, shard), ScanOptions{LineFilter: index.codec.keysFilter(shardTokens...)}, func(posting *Posting) error {
			if _, isWanted := wanted[posting.Key]; isWanted {
				found[core.RecordLocation{LogFile: posting.LogFile, Offset: posting.Offset}] = posting
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return found, nil
}

// selectTagMatch adds the postings of one match to set: the union of each
// group, intersected across groups. The smallest group drives the result.
func (index *Index) selectTagMatch(snapshot *Snapshot, match core.TagMatch, set *PostingSet) error {
	if len(match.Groups) == 0 {
		return nil
	}
	groups := make([]map[core.RecordLocation]*Posting, 0, len(match.Groups))
	for _, group := range match.Groups {
		if len(group) == 0 {
			return nil
		}
		locations, err := index.collectTagLocations(snapshot, group)
		if err != nil {
			return err
		}
		if len(locations) == 0 {
			return nil
		}
		groups = append(groups, locations)
	}
	sort.Slice(groups, func(i, j int) bool { return len(groups[i]) < len(groups[j]) })
	smallest := make([]*Posting, 0, len(groups[0]))
	for _, posting := range groups[0] {
		smallest = append(smallest, posting)
	}
	sort.Slice(smallest, func(i, j int) bool { return isBeforeInLogOrder(smallest[i], smallest[j]) })
	for _, posting := range smallest {
		location := core.RecordLocation{LogFile: posting.LogFile, Offset: posting.Offset}
		isInEveryGroup := true
		for _, other := range groups[1:] {
			if _, found := other[location]; !found {
				isInEveryGroup = false
				break
			}
		}
		if isInEveryGroup {
			if err := set.Add(posting); err != nil {
				return err
			}
		}
	}
	return nil
}

// HasEventWithAllTags reports whether one published event carries every
// token. Two events that carry one token each do not qualify. No event
// record is read.
func (index *Index) HasEventWithAllTags(snapshot *Snapshot, tokens []string) (bool, error) {
	groups := make([][]string, len(tokens))
	for position, token := range tokens {
		groups[position] = []string{token}
	}
	set := NewPostingSet()
	if err := index.selectTagMatch(snapshot, core.TagMatch{Groups: groups}, set); err != nil {
		return false, err
	}
	return set.Len() > 0, nil
}
