package index

import (
	"fmt"
	"sort"

	"github.com/genesisdb-io/genesisdb/v2/packages/core"
)

// A legacy directory cannot hold tagged events. A rebuild would not add
// the category, so this is not a corruption error.
var errTagsUnsupported = fmt.Errorf("%w: tag lookups need the current storage format", core.ErrUnsupportedStorageFormat)

// scanTagGroup visits the union of the tokens, scanning each shard once.
// A record with multiple matching tokens may be visited more than once.
func (index *Index) scanTagGroup(snapshot *Snapshot, tokens []string, visit func(*Posting) error) error {
	if !index.paths.hasCategory(categoryEventTags) {
		return errTagsUnsupported
	}
	tokensByShard := map[int][]string{}
	wanted := map[string]bool{}
	for _, token := range tokens {
		if !wanted[token] {
			wanted[token] = true
			shard := core.TagShardNumber(token)
			tokensByShard[shard] = append(tokensByShard[shard], token)
		}
	}
	shards := make([]int, 0, len(tokensByShard))
	for shard := range tokensByShard {
		shards = append(shards, shard)
	}
	sort.Ints(shards)
	for _, shard := range shards {
		options := ScanOptions{LineFilter: index.codec.keysFilter(tokensByShard[shard]...)}
		err := index.scanShard(snapshot, index.paths.shard(categoryEventTags, shard), options, func(posting *Posting) error {
			if wanted[posting.Key] {
				return visit(posting)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// smallestTagGroup counts postings rather than shard bytes since unrelated
// tokens may share a shard. Overlapping IN lists can overcount locations,
// but the smallest posting count still bounds the candidate map.
func (index *Index) smallestTagGroup(snapshot *Snapshot, groups [][]string) (int, error) {
	first, minimum := 0, int64(0)
	for position, group := range groups {
		var count int64
		err := index.scanTagGroup(snapshot, group, func(*Posting) error {
			count++
			return nil
		})
		if err != nil {
			return 0, err
		}
		if position == 0 || count < minimum {
			first, minimum = position, count
		}
	}
	return first, nil
}

// intersectTagGroups retains only record locations from the first group.
// The counter advances at most once per group, even for overlapping IN lists.
// Stream the last group directly to the result set. A nil set asks only for
// existence, but still scan through the published boundary to detect damage.
func (index *Index) intersectTagGroups(snapshot *Snapshot, groups [][]string, set *PostingSet) (bool, error) {
	if len(groups) > 1 {
		first, err := index.smallestTagGroup(snapshot, groups)
		if err != nil {
			return false, err
		}
		if first != 0 {
			groups = append([][]string(nil), groups...)
			groups[0], groups[first] = groups[first], groups[0]
		}
	}
	candidates := map[core.RecordLocation]int{}
	found := false
	for position, group := range groups {
		if len(group) == 0 {
			return false, nil
		}
		last := position == len(groups)-1
		advanced := false
		err := index.scanTagGroup(snapshot, group, func(posting *Posting) error {
			if found && set == nil {
				return nil
			}
			location := core.RecordLocation{LogFile: posting.LogFile, Offset: posting.Offset}
			if candidates[location] != position {
				return nil
			}
			if !last {
				candidates[location] = position + 1
				advanced = true
				return nil
			}
			found = true
			if set != nil {
				return set.Add(posting)
			}
			return nil
		})
		if err != nil {
			return false, err
		}
		if !advanced {
			break
		}
	}
	return found, nil
}

func (index *Index) selectTagMatch(snapshot *Snapshot, match core.TagMatch, set *PostingSet) error {
	_, err := index.intersectTagGroups(snapshot, match.Groups, set)
	return err
}

// HasEventWithAllTags reports whether one published event carries every
// token. Two events that carry one token each do not qualify. No event
// record is read.
func (index *Index) HasEventWithAllTags(snapshot *Snapshot, tokens []string) (bool, error) {
	groups := make([][]string, len(tokens))
	for position, token := range tokens {
		groups[position] = []string{token}
	}
	return index.intersectTagGroups(snapshot, groups, nil)
}
